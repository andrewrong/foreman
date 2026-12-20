package launch

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
)

// D-549: a requirement that upgrades tool versions downloads its own
// dependencies once, into its own cache, with a command that runs no
// dependency code. The warm version and the trunk cache are never written.

const (
	toolSigName    = "tool-sig"
	reqDirName     = "req"
	reqStateName   = "state.json"
	reqKeep        = 6 // requirement cache directories kept under master/req
	reqErrTail     = 2000
	reqVirtualName = "req-virtual"
)

// ErrReqWarm marks the failure of a requirement's dependency download.
var ErrReqWarm = errors.New("the download of the requirement's dependencies failed (not retried until its lockfile or tool files change)")

// ReqWarm describes one requirement's dependency download.
type ReqWarm struct {
	Master string // the project cache master (read for the live version's tool-sig only)
	Key    string // the requirement's session branch
	Src    string // the requirement's checkout
	Langs  []LangWarm
	// Sandbox runs the fetch commands; nil: the download fails, none runs outside it.
	Sandbox *LangSandbox
	Environ func() []string
}

// ReqWarmResult reports what a requirement download did.
type ReqWarmResult struct {
	// Dir is the requirement's own cache directory, set when it holds the
	// downloads of every root that needed one (now or before); "" otherwise.
	Dir     string
	Fetched bool   // a download ran now (false: nothing to do, or done before)
	Log     string // output of the fetch commands
}

// reqKeyName keeps a requirement key one safe path element.
func reqKeyName(key string) string {
	var b strings.Builder
	for _, r := range key {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	s := b.String()
	if s == "" || strings.Trim(s, ".") == "" {
		return ""
	}
	return s
}

// ReqCacheDir is the cache directory of requirement key under master, "" when
// there is no usable key or master.
func ReqCacheDir(master, key string) string {
	n := reqKeyName(key)
	if master == "" || n == "" {
		return ""
	}
	return filepath.Join(master, reqDirName, n)
}

// fetchEnv keeps a download from running dependency code: lifecycle scripts
// and the project's .pnpmfile hooks are off, in the spelling of pnpm 12
// (pnpm_config_*) and of pnpm 10 (npm_config_*), D-547 ①.
func fetchEnv() map[string]string {
	return map[string]string{
		"pnpm_config_ignore_scripts":  "true",
		"npm_config_ignore_scripts":   "true",
		"pnpm_config_ignore_pnpmfile": "true",
		"npm_config_ignore_pnpmfile":  "true",
	}
}

// toolSig is the signature of the tool versions a root declares: the
// toolchain files at the repository root and the root's packageManager.
func toolSig(src string, l LangWarm) string {
	sum, _, ok := nodemods.HashInputs(src, []string{"mise.toml", ".tool-versions", ".node-version", ".python-version"})
	if !ok {
		return ""
	}
	pm := ""
	if raw, err := os.ReadFile(filepath.Join(src, l.Dir, "package.json")); err == nil {
		var pj struct {
			PackageManager string `json:"packageManager"`
		}
		if json.Unmarshal(raw, &pj) == nil {
			pm = pj.PackageManager
		}
	}
	return sum + "|" + pm
}

func loadToolSigs(versionDir string) map[string]string {
	m := map[string]string{}
	if b, err := os.ReadFile(filepath.Join(versionDir, toolSigName)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// toolSigsReadable reports whether version dir holds a parseable tool-sig
// record (an empty one counts: every warm-up writes the file, D-553).
func toolSigsReadable(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, toolSigName))
	var m map[string]string
	return err == nil && json.Unmarshal(b, &m) == nil
}

// saveToolSigs records the tool signature of every root that warmed.
func saveToolSigs(root, src string, langs []LangWarm, failed []string) error {
	m := map[string]string{}
	for _, l := range langs {
		if s := toolSig(src, l); s != "" && !failedLang(failed, l) {
			m[langKey(l)] = s
		}
	}
	b, _ := json.Marshal(m)
	return writeFileAtomic(filepath.Join(root, toolSigName), b)
}

type reqEntry struct {
	Hash string `json:"hash"`
	Err  string `json:"err,omitempty"`
}

func loadReqState(dir string) map[string]reqEntry {
	m := map[string]reqEntry{}
	if b, err := os.ReadFile(filepath.Join(dir, reqStateName)); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// rootDepsChanged: the inputs of l differ from the live warm cache's (D-558).
func rootDepsChanged(ver, src string, l LangWarm) bool {
	for _, c := range l.Caches {
		if known, same := depsCompare(ver, src, c); known && !same {
			return true
		}
	}
	return false
}

// WarmRequirement downloads, once per lockfile content, the dependencies of the
// roots of w.Src whose tool signature or dependency inputs differ from what
// the live warm version recorded and whose profile has a fetch command. A live
// version without a tool record (warmed before D-549) never triggers it; WarmCurrent
// keeps such a version from being taken for current, so the next warm-up
// writes the record (D-553). A recorded failure
// for the same inputs is returned again without running anything.
func WarmRequirement(ctx context.Context, w ReqWarm) (res ReqWarmResult, _ error) {
	dir := ReqCacheDir(w.Master, w.Key)
	if dir == "" || w.Src == "" {
		return ReqWarmResult{}, nil
	}
	live, err := LiveVersion(w.Master)
	if err != nil {
		return ReqWarmResult{}, nil
	}
	ver := filepath.Join(w.Master, live)
	var todo []LangWarm
	for _, l := range w.Langs {
		old, ok := loadToolSigs(ver)[langKey(l)]
		if ok && len(l.Fetch) > 0 && (old != toolSig(w.Src, l) || rootDepsChanged(ver, w.Src, l)) {
			todo = append(todo, l)
		}
	}
	if len(todo) == 0 {
		return ReqWarmResult{}, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ReqWarmResult{}, err
	}
	unlock, err := flock(filepath.Join(dir, ".lock"), syscall.LOCK_EX)
	if err != nil {
		return ReqWarmResult{}, err
	}
	defer unlock()
	state := loadReqState(dir)
	var log bytes.Buffer
	defer func() { res.Log = log.String() }()
	for _, l := range todo {
		h := langHash(w.Src, l)
		if h == "" {
			continue
		}
		key := langKey(l)
		if e, ok := state[key]; ok && e.Hash == h {
			if e.Err != "" {
				return res, fmt.Errorf("%w: %s", ErrReqWarm, e.Err)
			}
			continue
		}
		ferr := fetchRoot(ctx, w, dir, l, &log)
		e := reqEntry{Hash: h}
		if ferr != nil {
			e.Err = ferr.Error()
			if t := log.String(); t != "" {
				e.Err += "\n" + t[max(0, len(t)-reqErrTail):]
			}
		}
		state[key] = e
		b, _ := json.Marshal(state)
		if err := writeFileAtomic(filepath.Join(dir, reqStateName), b); err != nil {
			return res, err
		}
		if ferr != nil {
			return res, fmt.Errorf("%w: %s", ErrReqWarm, e.Err)
		}
		res.Fetched = true
	}
	pruneReqDirs(w.Master, dir)
	res.Dir = dir
	return res, nil
}

// fetchRoot runs the fetch commands of l in the language sandbox with only a
// staging directory writable, then moves the filled caches into dir.
func fetchRoot(ctx context.Context, w ReqWarm, dir string, l LangWarm, log *bytes.Buffer) error {
	stage, err := os.MkdirTemp(dir, ".staging-")
	if err != nil {
		return err
	}
	defer removeAllWritable(stage)
	fl := l
	fl.Commands = l.Fetch
	fl.ExtraEnv = map[string]string{}
	for k, v := range l.ExtraEnv {
		fl.ExtraEnv[k] = v
	}
	for k, v := range fetchEnv() {
		fl.ExtraEnv[k] = v
	}
	names := langCacheNames([]LangWarm{fl})
	// pnpm fetch also builds a virtual store beside the project's node_modules;
	// it goes to a throwaway directory of the staging area instead, so the
	// checkout is left as it was (and a later install need not purge it).
	run := fl
	run.Caches = map[string]string{"pnpm_config_virtual_store_dir": reqVirtualName, "npm_config_virtual_store_dir": reqVirtualName}
	for k, v := range fl.Caches {
		run.Caches[k] = v
	}
	for _, n := range langCacheNames([]LangWarm{run}) {
		if err := os.MkdirAll(filepath.Join(stage, n), 0o700); err != nil {
			return err
		}
	}
	defer removeNewModules(w.Src, l.Dir)()
	ww := Warm{Src: w.Src, Sandbox: w.Sandbox, Langs: []LangWarm{run}, Environ: w.Environ}
	pol, cleanup, err := langPolicy(ww, stage)
	defer cleanup()
	if err != nil {
		return err
	}
	if err := runLangCommands(ctx, ww, pol, run, log); err != nil {
		return err
	}
	if err := checkLangFilled(stage, fl); err != nil {
		return err
	}
	for _, n := range names {
		dst := filepath.Join(dir, n)
		removeAllWritable(dst)
		if err := os.Rename(filepath.Join(stage, n), dst); err != nil {
			return err
		}
	}
	return nil
}

// pruneReqDirs keeps the reqKeep most recently used requirement directories
// (and always keep), best effort.
func pruneReqDirs(master, keep string) {
	root := filepath.Join(master, reqDirName)
	es, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type ent struct {
		path string
		mod  int64
	}
	var all []ent
	for _, e := range es {
		p := filepath.Join(root, e.Name())
		if fi, err := os.Lstat(p); err == nil && fi.IsDir() && p != keep {
			all = append(all, ent{p, fi.ModTime().UnixNano()})
		}
	}
	slices.SortFunc(all, func(a, b ent) int { return cmp.Compare(b.mod, a.mod) })
	for i := reqKeep - 1; i < len(all); i++ {
		removeAllWritable(all[i].path)
	}
}

// removeNewModules notes which node_modules directories of the checkout exist
// now and returns a function that removes the ones that appeared since: a
// fetch can leave a bare one behind, and the install after it would have to
// purge it (which pnpm refuses without a terminal).
func removeNewModules(src, dir string) func() {
	var fresh []string
	for _, d := range []string{src, filepath.Join(src, dir)} {
		nm := filepath.Join(d, "node_modules")
		if _, err := os.Lstat(nm); err != nil {
			fresh = append(fresh, nm)
		}
	}
	return func() {
		for _, nm := range fresh {
			removeAllWritable(nm)
		}
	}
}
