package launch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// ErrWarming is returned when another warm-up of the same master is running.
var ErrWarming = errors.New("launch: the project cache is already being warmed")

// Warm describes one warm-up of the project cache master. The Go steps run
// outside the sandbox, in foremand, so they must never execute project code:
// only commands that download modules and compile (see warmSteps). The commands
// of other languages run project dependency code and run in the sandbox
// (LangSandbox).
type Warm struct {
	Master string // FOREMAN_HOME/cache/<p>
	Src    string // checkout of the default branch (its toolchain already resolved)
	Commit string // the commit Src is at; recorded as warm/commit
	// Path is the PATH for the go tool (the resolved toolchain first, D-085).
	Path string
	// Environ supplies the proxy and TLS settings forwarded to go (GOPROXY ...);
	// nil means the process environment. Nothing else is inherited.
	Environ func() []string
	// Langs are the warm-ups of the language roots other than Go (D-135); the
	// Go steps run as before whenever Src has a go.mod.
	Langs []LangWarm
	// Sandbox runs the language warm-ups (D-135); nil: they fail, none runs
	// outside the sandbox.
	Sandbox *LangSandbox
}

// WarmResult reports what a warm-up did.
type WarmResult struct {
	Warmed bool   // false: the master was already warm for Commit
	Log    string // output of the steps; a failed compile is noted here
	// LangFailed lists the language warm-ups that failed (they do not fail the
	// warm-up): "<lang> <dir>: <reason>".
	LangFailed []string
}

// warmSteps are the go invocations that fill the cache. None of them runs a
// project binary: `go mod download` only fetches; `go build ./...` compiles
// (no go generate, no cgo program is executed, cgo only invokes the C
// compiler); `go test -run '^$' -exec true` compiles every test binary, and
// its -exec wrapper means a test binary is handed to /usr/bin/true as an
// argument, never started; `go build tool` compiles the tools go.mod declares,
// with cgo on and off (D-656). Those two run without -trimpath, as `go tool`
// ignores that flag, and so only once the version is at its final path, which
// their cache keys then carry (D-659). A failing compile does not abort the
// warm-up (the cache is still useful); a failing download does. The linked test
// binaries go under the scratch TMPDIR, which follows the tmp root (D-543 ③:
// why not skip the link).
func warmSteps(execTrue string) []warmStep {
	tools := []string{"build", "-o", os.DevNull, "tool"}
	flags := "GOFLAGS=-modcacherw -buildvcs=false"
	return []warmStep{
		{args: []string{"mod", "download"}, fatal: true},
		{args: []string{"build", "./..."}},
		{args: []string{"test", "-count=1", "-run", "^$", "-exec", execTrue, "./..."}},
		{args: tools, env: []string{flags}, tool: true},
		{args: tools, env: []string{flags, "CGO_ENABLED=0"}, tool: true},
	}
}

type warmStep struct {
	args        []string
	fatal, tool bool
	env         []string // added to the environment of the step
}

func forwardedEnv() []string {
	return []string{"GOPROXY", "GONOPROXY", "GONOSUMDB", "GOPRIVATE", "GOSUMDB", "GOINSECURE",
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy", "SSL_CERT_FILE", "SSL_CERT_DIR",
	}
}

// registryEnv names the package registry settings forwarded to the language
// warm-ups (D-135).
func registryEnv() []string {
	return []string{"NPM_CONFIG_REGISTRY", "npm_config_registry", "COREPACK_NPM_REGISTRY", "UV_INDEX_URL", "UV_DEFAULT_INDEX", "UV_EXTRA_INDEX_URL", "PIP_INDEX_URL"}
}

// WarmCache fills master/warm for w.Commit unless it already holds it. The
// new cache is built in a staging directory beside warm/ and becomes the next
// version (D-178: see lease.go); a warm-up writes only its own staging version.
func WarmCache(ctx context.Context, w Warm) (WarmResult, error) {
	if w.Master == "" || w.Src == "" || w.Commit == "" || w.Path == "" {
		return WarmResult{}, errors.New("launch: warm: Master, Src, Commit and Path are required")
	}
	unlock, err := flock(filepath.Join(w.Master, ".warm.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return WarmResult{}, ErrWarming
	}
	if err != nil {
		return WarmResult{}, err
	}
	defer unlock()
	if WarmCurrent(w.Master, w.Commit) {
		return WarmResult{}, nil
	}
	sweepResidue(w.Master)
	_ = ensureVersioned(w.Master)
	pruneVersions(w.Master)
	// D-178 ⑧: extend the live version in place when it can take it; otherwise
	// (none yet, an older format, past the size bound) build a fresh, empty one.
	// Nothing is cloned from the live version either way.
	root := extendable(w.Master)
	stage := ""
	if root == "" {
		var err error
		if stage, err = os.MkdirTemp(w.Master, ".staging-"); err != nil {
			return WarmResult{}, err
		}
		defer removeAllWritable(stage)
		root = stage
	}
	scratch, err := warmScratchDir(w.Master)
	if err != nil {
		return WarmResult{}, err
	}
	defer removeAllWritable(scratch)
	defer shorttmp.HoldDir(scratch)() // D-629: no sweep while the warm-up runs
	dirs := map[string]string{"home": filepath.Join(scratch, "home"), "tmp": filepath.Join(scratch, "tmp")}
	for _, n := range []string{goCacheName, goModCacheName} {
		dirs[n] = filepath.Join(root, n)
	}
	stageLangDirs(w, root, dirs)
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return WarmResult{}, err
		}
	}
	suppressGoTrim(dirs[goCacheName])
	env := warmEnv(w, dirs)
	var log bytes.Buffer
	_, noMod := os.Stat(filepath.Join(w.Src, "go.mod"))
	if noMod == nil {
		if err := runWarmSteps(ctx, w, env, false, &log); err != nil {
			return WarmResult{Log: log.String()}, err
		}
	}
	hashes := loadLangHashes(root)
	nodes := loadNodes(root, w.Langs)
	langFailed := runLangWarm(ctx, w, root, hashes, nodes, &log)
	next := map[string]string{}
	for _, l := range w.Langs {
		if h := langHash(w.Src, l); h != "" && !failedLang(langFailed, l) {
			next[langKey(l)] = h
		}
	}
	// Everything below marks the commit warmed: it happens only after the steps
	// succeeded, and each file is replaced atomically.
	if err := saveLangHashes(root, next); err != nil {
		return WarmResult{}, err
	}
	if err := saveToolSigs(root, w.Src, w.Langs, langFailed); err != nil {
		return WarmResult{}, err
	}
	if err := WriteDepInputs(root, w.Src, w.Langs, langFailed); err != nil {
		return WarmResult{}, err
	}
	if err := nodemods.SaveRecord(root, nodes); err != nil {
		return WarmResult{}, err
	}
	if err := buildUvTemplates(ctx, w, root, finalVersionDir(w.Master, root, stage), langFailed, &log); err != nil { // D-592
		return WarmResult{}, err
	}
	// A cancelled language warm-up only looks like a failed language (D-687).
	if err := ctx.Err(); err != nil {
		return WarmResult{Log: log.String()}, fmt.Errorf("launch: warm: %w", err)
	}
	if err := writeFileAtomic(filepath.Join(root, warmFormatName), []byte(warmFormat)); err != nil {
		return WarmResult{}, err
	}
	err = publishWarm(ctx, w, env, root, stage, noMod == nil, &log)
	return WarmResult{Warmed: err == nil, Log: log.String(), LangFailed: langFailed}, err
}

// publishWarm swaps a staged version in, then, for a go module, builds its tools
// with the Go caches at the version's final path (D-659), and only then marks
// the commit warmed: a warm-up ended half way is done again (D-687).
func publishWarm(ctx context.Context, w Warm, env []string, root, stage string, goMod bool, log *bytes.Buffer) error {
	final := finalVersionDir(w.Master, root, stage)
	if stage != "" {
		if err := swapIn(w.Master, stage); err != nil {
			return err
		}
	}
	if goMod {
		env = append(env, "GOCACHE="+filepath.Join(final, goCacheName), "GOMODCACHE="+filepath.Join(final, goModCacheName))
		if err := runWarmSteps(ctx, w, env, true, log); err != nil {
			return err
		}
	}
	return writeFileAtomic(filepath.Join(final, warmCommitName), []byte(w.Commit))
}

// scratchPrefix names the warm-up scratch directories of master in the tmp root.
func scratchPrefix(master string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(master)))
	return "fws-" + hex.EncodeToString(sum[:])[:6] + "-"
}

func failedLang(failed []string, l LangWarm) bool {
	return slices.ContainsFunc(failed, func(f string) bool { return strings.HasPrefix(f, langKey(l)+":") })
}

// runWarmSteps runs the tool steps of warmSteps, or the others, in w.Src with
// env, logging to log.
func runWarmSteps(ctx context.Context, w Warm, env []string, tool bool, log *bytes.Buffer) error {
	goBin, err := lookPath("go", w.Path)
	if err != nil {
		return err
	}
	execTrue := "/usr/bin/true"
	if _, err := os.Stat(execTrue); err != nil {
		execTrue = "/bin/true"
	}
	for _, s := range warmSteps(execTrue) {
		if s.tool != tool {
			continue
		}
		fmt.Fprintf(log, "$ %s\n", strings.Join(slices.Concat(s.env, []string{"go"}, s.args), " "))
		cmd := exec.CommandContext(ctx, goBin, s.args...)
		cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = w.Src, slices.Concat(env, s.env), log, log
		// D-687: a cancelled warm-up ends the go command's own group, compilers
		// included; WaitDelay is the backstop for one that left it.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return killGroup(cmd) }
		cmd.WaitDelay = 5 * time.Second
		err := cmd.Run()
		if errors.Is(err, exec.ErrWaitDelay) { // go succeeded; only a lingering child held the output
			err = nil
		}
		if err != nil {
			if ctx.Err() != nil || s.fatal {
				return fmt.Errorf("launch: warm: go %s: %w", s.args[0], err)
			}
			fmt.Fprintf(log, "(continuing: %v)\n", err)
			slog.Warn("warm step failed: the cache is only slower", "master", w.Master, "step", s.args, "err", err)
		}
	}
	return nil
}

// swapIn makes stage the live warm version: it becomes master/v-<id> and the
// warm link is repointed with one atomic rename (D-178). Runs that leased the
// old version keep reading it; it is removed once none does.
func swapIn(master, stage string) error {
	if err := ensureVersioned(master); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	name := versionPrefix + strings.TrimPrefix(filepath.Base(stage), ".staging-")
	if err := os.Rename(stage, filepath.Join(master, name)); err != nil {
		return err
	}
	unlock, err := flock(filepath.Join(master, swapLockName), syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer unlock()
	tmp := filepath.Join(master, ".warm-new")
	_ = os.Remove(tmp)
	if err := os.Symlink(name, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(master, warmDirName)); err != nil {
		return err
	}
	pruneVersions(master)
	return nil
}

// warmScratchDir makes the warm-up's scratch directory (HOME and TMPDIR of the
// go tool: build intermediates and downloads that are deleted again). With a
// tmp root configured (D-499) it lives there, on the RAM disk, not on the
// volume of the cache; without one, or with less than shorttmp.MinFree free
// there (D-543), it stays in the cache dir.
func warmScratchDir(master string) (string, error) {
	if os.Getenv(TmpRootEnv) == "" {
		return os.MkdirTemp(master, ".scratch-")
	}
	root, err := ShortTmpRoot()
	if err != nil {
		return "", err
	}
	if !shorttmp.HasRoom(root) {
		slog.Warn("tmp root is short of free space: warm-up scratch in the cache dir", "root", root)
		return os.MkdirTemp(master, ".scratch-")
	}
	slog.Info("warm-up scratch in the tmp root", "root", root)
	return os.MkdirTemp(root, scratchPrefix(master))
}

// sweepResidue removes what a crashed warm-up left behind. The caller holds
// the warm lock, so nothing of this master is in use: the scratch directories
// in the tmp root carry a tag of the master, so another project's live warm-up
// is not touched.
func sweepResidue(master string) {
	stale := func(n string) bool {
		return strings.HasPrefix(n, ".staging-") || strings.HasPrefix(n, ".scratch-") || strings.HasPrefix(n, ".old-") || strings.HasPrefix(n, ".dead-")
	}
	sweep := func(dir string, match func(string) bool) {
		es, _ := os.ReadDir(dir)
		for _, e := range es {
			if match(e.Name()) {
				removeAllWritable(filepath.Join(dir, e.Name()))
			}
		}
	}
	if root, err := ShortTmpRoot(); err == nil && os.Getenv(TmpRootEnv) != "" {
		sweep(root, func(n string) bool { return strings.HasPrefix(n, scratchPrefix(master)) })
	}
	sweep(master, stale)
}

func warmEnv(w Warm, dirs map[string]string) []string {
	environ := os.Environ
	if w.Environ != nil {
		environ = w.Environ
	}
	env := []string{
		"PATH=" + w.Path, "HOME=" + dirs["home"], "TMPDIR=" + dirs["tmp"], "LANG=en_US.UTF-8",
		"GOCACHE=" + dirs[goCacheName], "GOMODCACHE=" + dirs[goModCacheName],
		// Same flags as the sessions (build cache keys), no VCS stamping (it would run git in the checkout),
		// and never fetch another Go toolchain: the resolved one is the one.
		"GOFLAGS=" + policy.DefaultGoFlags + " -buildvcs=false", "GOTOOLCHAIN=local",
		// The warm-up builds the whole project: keep it to two CPUs like L0 (CF-12 default),
		// so it does not take the machine.
		"GOMAXPROCS=2",
	}
	for _, kv := range environ() {
		name, _, _ := strings.Cut(kv, "=")
		if slices.Contains(forwardedEnv(), name) {
			env = append(env, kv)
		}
	}
	return env
}

// lookPath finds name in the colon-separated path.
func lookPath(name, path string) (string, error) {
	for _, d := range filepath.SplitList(path) {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", fmt.Errorf("launch: warm: %s not found on PATH %q", name, path)
}

// removeAllWritable is shorttmp.RemoveAll (it restores owner write on every
// directory below path: a Go module cache without -modcacherw is read-only)
// that reports a failure instead of dropping it (D-601).
func removeAllWritable(path string) {
	if err := shorttmp.RemoveAll(path); err != nil {
		slog.Warn("launch: removal failed, leftover stays", "path", path, "err", err)
	}
}

// finalVersionDir is where a warm build in root will live once swapIn has renamed its staging dir (root itself
// when the build is in place).
func finalVersionDir(master, root, stage string) string {
	if stage == "" {
		return root
	}
	return filepath.Join(master, versionPrefix+strings.TrimPrefix(filepath.Base(stage), ".staging-"))
}
