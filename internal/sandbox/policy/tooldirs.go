package policy

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ToolDir is one read-only grant for an installed toolchain (D-383).
type ToolDir struct {
	Class  string // brew, go, rust, node, python, local
	Dir    string // resolved absolute directory
	Source string // the query that named it, e.g. "go env GOROOT"
}

// ToolSkip is a directory or tool that was not granted, with the reason.
type ToolSkip struct {
	Class  string
	Dir    string
	Source string
	Reason string
}

// Prober asks the installed tools where they live. Every field is injectable so
// the discovery runs without the real tools.
type Prober struct {
	Home     string                                                                // owner home, for the tools' documented defaults
	LookPath func(name string) (string, error)                                     // exec.LookPath
	Run      func(ctx context.Context, bin string, args ...string) (string, error) // stdout of the tool
	Getenv   func(key string) string
}

// SystemProber is the Prober over the real PATH and environment.
func SystemProber(home string) Prober {
	return Prober{Home: home, LookPath: exec.LookPath, Getenv: os.Getenv, Run: runTool}
}

func runTool(ctx context.Context, bin string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second) // real-clock: bounds a child process
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	return string(out), err
}

// OwnerSecretPaths are the credential locations under home that no toolchain
// grant may cover or enter.
func OwnerSecretPaths(home string) []string {
	var out []string
	for _, s := range ownerSecretDirs() {
		out = append(out, filepath.Join(home, s))
	}
	return out
}

// ToolDirPaths are the directories of ds.
func ToolDirPaths(ds []ToolDir) []string {
	out := make([]string, 0, len(ds))
	for _, d := range ds {
		out = append(out, d.Dir)
	}
	return out
}

// DiscoverAndLog runs DiscoverToolDirs and logs every granted directory once
// with its class and the query that named it, and every refusal or skip.
func DiscoverAndLog(ctx context.Context, log *slog.Logger, pr Prober, extraSecrets []string) []ToolDir {
	granted, skipped := DiscoverToolDirs(ctx, pr, extraSecrets)
	for _, d := range granted {
		log.Info("toolchain directory is readable in the sandbox", "class", d.Class, "dir", d.Dir, "source", d.Source)
	}
	for _, s := range skipped {
		log.Warn("toolchain directory not granted", "class", s.Class, "dir", s.Dir, "source", s.Source, "reason", s.Reason)
	}
	return granted
}

// finder collects grants and skips for one discovery run.
type finder struct {
	ctx     context.Context
	pr      Prober
	secrets []string
	seen    map[string]bool
	granted []ToolDir
	skipped []ToolSkip
}

// DiscoverToolDirs asks each installed toolchain for its install and cache
// directories (D-383). A tool that is not installed is skipped silently; a
// directory that is missing, relative, or that covers or lies inside a secret
// (home credentials plus extraSecrets) is refused and reported in skipped.
func DiscoverToolDirs(ctx context.Context, pr Prober, extraSecrets []string) (granted []ToolDir, skipped []ToolSkip) {
	f := &finder{ctx: ctx, pr: pr, seen: map[string]bool{}}
	f.secrets = append(OwnerSecretPaths(pr.Home), extraSecrets...)
	for _, s := range f.secrets {
		if r, err := filepath.EvalSymlinks(s); err == nil {
			f.secrets = append(f.secrets, r)
		}
	}
	f.brewGo()
	f.rust()
	f.node()
	f.python()
	f.opt("local", filepath.Join(pr.Home, ".local/bin"), "~/.local/bin")
	return f.granted, f.skipped
}

func (f *finder) add(class, dir, source string) {
	skip := func(why string) { f.skipped = append(f.skipped, ToolSkip{class, dir, source, why}) }
	if dir == "" {
		return
	}
	if !filepath.IsAbs(dir) {
		skip("not an absolute path")
		return
	}
	r, err := filepath.EvalSymlinks(dir)
	if err != nil {
		skip("missing")
		return
	}
	for _, s := range f.secrets {
		if within(r, s) || within(s, r) {
			skip("covers or enters secret " + s)
			return
		}
	}
	if !f.seen[r] {
		f.seen[r] = true
		f.granted = append(f.granted, ToolDir{class, r, source})
	}
}

// opt is for conventional locations of tools that may not be installed: a
// missing one is silent, not a skip.
func (f *finder) opt(class, dir, source string) {
	if _, err := os.Stat(dir); err == nil {
		f.add(class, dir, source)
	}
}

// first is the first output line of the tool's own query; "" when the tool is
// not installed or the query fails (a failure is reported).
func (f *finder) first(class, tool string, args ...string) (line, source string) {
	bin, err := f.pr.LookPath(tool)
	if err != nil {
		return "", ""
	}
	source = tool + " " + strings.Join(args, " ")
	out, err := f.pr.Run(f.ctx, bin, args...)
	if err != nil {
		f.skipped = append(f.skipped, ToolSkip{class, "", source, "query failed: " + err.Error()})
		return "", source
	}
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l, source
		}
	}
	return "", source
}

func (f *finder) envOr(key, def string) string {
	if v := f.pr.Getenv(key); v != "" {
		return v
	}
	return def
}

func (f *finder) brewGo() {
	if p, src := f.first("brew", "brew", "--prefix"); p != "" {
		for _, sub := range []string{"Cellar", "opt", "bin"} {
			f.add("brew", filepath.Join(p, sub), src)
		}
	}
	if p, src := f.first("go", "go", "env", "GOROOT"); p != "" {
		// GOMODCACHE and GOCACHE are not granted: sessions get foreman's own
		// warm clones of them (D-178), never the host caches.
		f.add("go", p, src)
	}
}

func (f *finder) rust() {
	if p, src := f.first("rust", "rustup", "show", "home"); p != "" {
		// The rustup home holds settings.toml (the default toolchain) next to
		// toolchains/; it has no credentials, unlike the cargo home.
		f.add("rust", p, src)
	}
	// Only bin and registry of the cargo home: credentials.toml lives in its root.
	cargo := f.envOr("CARGO_HOME", filepath.Join(f.pr.Home, ".cargo"))
	for _, sub := range []string{"bin", "registry"} {
		f.opt("rust", filepath.Join(cargo, sub), "CARGO_HOME")
	}
}

func (f *finder) node() {
	f.opt("node", filepath.Join(f.envOr("NVM_DIR", filepath.Join(f.pr.Home, ".nvm")), "versions"), "NVM_DIR")
	volta := f.envOr("VOLTA_HOME", filepath.Join(f.pr.Home, ".volta"))
	for _, sub := range []string{"tools", "bin"} {
		f.opt("node", filepath.Join(volta, sub), "VOLTA_HOME")
	}
	if d := f.pr.Getenv("FNM_DIR"); d != "" {
		f.opt("node", filepath.Join(d, "node-versions"), "FNM_DIR")
	}
	if p, src := f.first("node", "npm", "config", "get", "cache"); p != "" {
		f.add("node", p, src)
	}
}

func (f *finder) python() {
	if p, src := f.first("python", "uv", "python", "dir"); p != "" {
		f.add("python", p, src)
	}
	if p, src := f.first("python", "uv", "cache", "dir"); p != "" {
		f.add("python", p, src)
	}
	if p, src := f.first("python", "pyenv", "root"); p != "" {
		for _, sub := range []string{"versions", "shims"} {
			f.add("python", filepath.Join(p, sub), src)
		}
	}
}
