package launch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

// LangSandbox is what runs the language warm-ups (D-135): their commands run
// project dependency code (lifecycle scripts, build backends), so they run under
// the sandbox launcher with the policy of a session: package hosts allowed,
// writes limited to the checkout, the staged caches and a short run directory,
// at low CPU priority. A launcher that cannot sandbox fails them (nothing runs
// outside).
type LangSandbox struct {
	Launcher Launcher
	// Inputs are the run-independent policy inputs, with the checkout's
	// toolchain already added; SessionRepo, RunTmp, CacheRoot, ProjectCacheDir
	// and LangCaches are set per warm-up.
	Inputs policy.Inputs
}

// LangWarm is the warm-up of one language root besides Go (D-135): the commands
// of the language profile's warm list, run in the root with network access
// (package hosts only), filling the profile's caches.
type LangWarm struct {
	Lang string
	Dir  string // root, relative to Warm.Src ("." for the repository root)
	// Caches maps an environment variable to the name of its directory in the
	// project cache master (warm/<name>).
	Caches map[string]string
	// Commands are the argv lists, placeholders already expanded.
	Commands [][]string
	// Fetch are the argv lists a requirement that upgrades tools runs once to
	// download its own dependencies (D-549): commands that run no dependency
	// code. Empty: the root has none. Not part of the warm-up itself.
	Fetch [][]string
	// ExtraEnv is added to the environment of every command of this value.
	ExtraEnv map[string]string
	// GoCaches: the commands read the staged Go caches as a session does (D-656).
	GoCaches bool
}

// langCacheNames returns the distinct cache directory names of the roots.
func langCacheNames(langs []LangWarm) []string {
	seen := map[string]bool{}
	var out []string
	for _, l := range langs {
		for _, n := range l.Caches {
			if !seen[n] {
				seen[n] = true
				out = append(out, n)
			}
		}
	}
	return out
}

// langConcurrency keeps the package managers from using every core.
func langConcurrency() map[string]string {
	return map[string]string{"UV_CONCURRENT_DOWNLOADS": "4", "UV_CONCURRENT_BUILDS": "2", "UV_CONCURRENT_INSTALLS": "2"}
}

// runLangWarm runs the warm commands of every language root in the sandbox. A
// failure never fails the warm-up (the Go cache is still useful, and an
// unreadable language must not stop the others): it is returned per language
// for the warm-up log.
func runLangWarm(ctx context.Context, w Warm, stage string, done map[string]string, nodes nodemods.Record, log *bytes.Buffer) []string {
	if len(w.Langs) == 0 {
		return nil
	}
	pol, cleanup, perr := langPolicy(w, stage)
	defer cleanup()
	var failed []string
	tool := ""
	if perr == nil {
		tool = nodemods.ToolIdentity(pol.Env())
	}
	for _, l := range w.Langs {
		plan, planned := nodemods.PlanFor(w.Src, l.Dir, l.Commands, langInputFiles(l), tool)
		if h := langHash(w.Src, l); h != "" && done[langKey(l)] == h && (!planned || nodes.Captured(stage, l.Dir, plan)) {
			fmt.Fprintf(log, "(%s: inputs unchanged, caches kept)\n", l.Lang)
			continue
		}
		err := perr
		if err == nil {
			run := pol
			if l.GoCaches {
				run = pol.WithWarm(policy.Warm{Dir: stage, Shared: []string{goModCacheName}, ProgExe: w.Sandbox.Launcher.progExe()})
			}
			err = runLangCommands(ctx, w, run, l, log)
		}
		if err == nil {
			err = checkLangFilled(stage, l)
		}
		if err == nil && planned {
			captureNode(w.Src, stage, l, plan, nodes, log)
		}
		if err != nil {
			fmt.Fprintf(log, "(continuing: %s: %v)\n", l.Lang, err)
			failed = append(failed, fmt.Sprintf("%s %s: %v", l.Lang, l.Dir, err))
		}
	}
	return failed
}

// langPolicy builds the policy of the language warm-ups: the checkout is the
// session repo, a short temporary directory the run directory and the language
// caches of the roots the only writable parts of the warm version. The Go
// caches and the version's record files are not writable from there: the
// warm-up runs dependency code (lifecycle scripts, build backends).
func langPolicy(w Warm, stage string) (policy.Policy, func(), error) {
	noop := func() {}
	sb := w.Sandbox
	if sb == nil || (!sb.Launcher.Sandboxed() && !sb.Launcher.PassThrough) {
		return policy.Policy{}, noop, errors.New("language warm-up needs the sandbox launcher; not run outside it")
	}
	root, err := ShortTmpRoot()
	if err != nil {
		return policy.Policy{}, noop, err
	}
	run, err := os.MkdirTemp(root, "fw-")
	if err != nil {
		return policy.Policy{}, noop, err
	}
	release := shorttmp.HoldDir(run) // D-629: no sweep while the commands run
	cleanup := func() {
		release()
		removeAllWritable(run)
	}
	in := sb.Inputs
	in.SessionRepo, in.RunTmp, in.CacheRoot, in.ShortTmp, in.ProjectCacheDir = w.Src, run, "", "", ""
	in.CacheDirs = map[string]string{}
	in.LangCaches = map[string]string{}
	for _, l := range w.Langs {
		for v, name := range l.Caches {
			in.LangCaches[v] = name
			in.CacheDirs[name] = filepath.Join(stage, name)
		}
	}
	pol, err := policy.New(in)
	if err != nil {
		cleanup()
		return policy.Policy{}, noop, err
	}
	return pol, cleanup, nil
}

func runLangCommands(ctx context.Context, w Warm, pol policy.Policy, l LangWarm, log *bytes.Buffer) error {
	extra := map[string]string{}
	for k, v := range langConcurrency() {
		extra[k] = v
	}
	for k, v := range l.ExtraEnv {
		extra[k] = v
	}
	environ := os.Environ
	if w.Environ != nil {
		environ = w.Environ
	}
	for _, kv := range environ() { // a private registry the owner configured
		if name, val, _ := strings.Cut(kv, "="); slices.Contains(registryEnv(), name) {
			extra[name] = val
		}
	}
	for _, argv := range l.Commands {
		fmt.Fprintf(log, "$ (%s) %s\n", l.Dir, strings.Join(argv, " "))
		ex, err := w.Sandbox.Launcher.Run(ctx, pol, argv, IO{Stdout: log, Stderr: log, Dir: l.Dir, ExtraEnv: extra, NoGoCache: !l.GoCaches, Nice: true})
		if err == nil && ex.Code != 0 {
			err = fmt.Errorf("exit %d", ex.Code)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", strings.Join(argv[:min(len(argv), 3)], " "), err)
		}
	}
	return nil
}

// checkLangFilled fails a language warm-up whose commands succeeded but left
// every cache directory of the root empty (D-159): nothing a later offline run
// could use was produced (the package manager wrote its store somewhere else),
// which must be reported, not recorded as a warm cache.
func checkLangFilled(stage string, l LangWarm) error {
	if len(l.Caches) == 0 || len(l.Commands) == 0 {
		return nil
	}
	var names []string
	for _, n := range l.Caches {
		if es, err := os.ReadDir(filepath.Join(stage, n)); err != nil || len(es) > 1 || (len(es) == 1 && es[0].Name() != "_logs") { // npm logs into its cache even when it fetched nothing (D-359)
			return nil
		}
		names = append(names, n)
	}
	slices.Sort(names)
	return fmt.Errorf("warm commands succeeded but filled no cache (%s empty)", strings.Join(names, ", "))
}

// stageLangDirs names the directory of every language cache under root.
func stageLangDirs(w Warm, root string, dirs map[string]string) {
	for _, n := range langCacheNames(w.Langs) {
		dirs[n] = filepath.Join(root, n)
	}
}
