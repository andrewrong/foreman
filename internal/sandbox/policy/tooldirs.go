package policy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ToolDir is one read-only grant for an installed toolchain (D-383).
type ToolDir struct {
	Class  string // brew, go, rust, node, python, bin
	Tool   string // the tool that needs it, e.g. cargo
	Dir    string // resolved absolute directory
	Source string // the query that named it, e.g. "go env GOROOT"
}

// ToolSkip is a directory or tool that was not granted, with the reason.
type ToolSkip struct {
	Class  string
	Tool   string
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

// toolClass says which family of query a tool belongs to.
func toolClass() map[string]string {
	return map[string]string{
		"brew": "brew", "go": "go",
		"cargo": "rust", "rustc": "rust", "rustup": "rust", "rustfmt": "rust", "cargo-clippy": "rust", "clippy-driver": "rust",
		"node": "node", "npm": "node", "npx": "node", "pnpm": "node", "yarn": "node", "corepack": "node",
		"python": "python", "python3": "python", "pip": "python", "uv": "python", "uvx": "python", "pyenv": "python",
	}
}

// finder collects grants and skips for one discovery run.
type finder struct {
	ctx     context.Context
	pr      Prober
	secrets []string
	seen    map[string]bool
	classed map[string]bool
	tool    string // the tool being resolved
	granted []ToolDir
	skipped []ToolSkip
}

// DiscoverToolDirs resolves each tool of the project to where it runs from on
// this machine and asks the tool itself for the directories it reads (D-383):
// the install root of its binary plus, for a toolchain with its own home (go,
// rust, node, python, brew), the answer of its own query. Caches are never
// asked for: a Run's caches are foreman's warm ones (D-135, D-178). A tool
// that is not installed is skipped silently; a directory that is missing,
// relative, or that covers or lies inside a secret (home credentials plus
// extraSecrets) is refused and reported in skipped.
func DiscoverToolDirs(ctx context.Context, pr Prober, tools []string, extraSecrets []string) (granted []ToolDir, skipped []ToolSkip) {
	f := &finder{ctx: ctx, pr: pr, seen: map[string]bool{}, classed: map[string]bool{}}
	f.secrets = append(OwnerSecretPaths(pr.Home), extraSecrets...)
	for _, s := range f.secrets {
		if r, err := filepath.EvalSymlinks(s); err == nil {
			f.secrets = append(f.secrets, r)
		}
	}
	for _, t := range tools {
		f.tool = t
		bin, err := pr.LookPath(t)
		if err != nil {
			continue
		}
		f.binary(bin)
		switch toolClass()[t] {
		case "brew":
			f.once("brew", f.brew)
		case "go":
			f.once("go", f.goroot)
		case "rust":
			f.once("rust", f.rust)
		case "node":
			f.once("node", f.node)
		case "python":
			if t == "pyenv" {
				f.once("pyenv", f.pyenv)
			} else {
				f.once("uv", f.uvPython)
			}
		}
	}
	return f.granted, f.skipped
}

func (f *finder) once(class string, fn func()) {
	if !f.classed[class] {
		f.classed[class] = true
		fn()
	}
}

// binary grants where the tool's binary really lives: the install root for a
// versioned layout (installs/<tool>/<ver>/bin, Cellar/<f>/<ver>/bin), else the
// bin directory itself. System directories are readable already.
func (f *finder) binary(bin string) {
	if strings.Contains(bin, "/mise/shims/") {
		// A shim resolves to the mise binary, which cannot pick a version here
		// (the owner's global mise config is not readable): granting its directory
		// would not make the tool run.
		f.skipped = append(f.skipped, ToolSkip{"bin", f.tool, filepath.Dir(bin), "command -v " + f.tool,
			"mise shim: declare " + f.tool + " in the project's mise.toml"})
		return
	}
	r, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return
	}
	dir := filepath.Dir(r)
	for _, sys := range []string{"/usr/", "/bin/", "/sbin/", "/System/", "/Library/"} {
		if strings.HasPrefix(dir+"/", sys) {
			return
		}
	}
	if filepath.Base(dir) == "bin" && (strings.Contains(dir, "/installs/") || strings.Contains(dir, "/Cellar/")) {
		dir = filepath.Dir(dir)
	}
	f.add("bin", dir, "command -v "+f.tool)
}

func (f *finder) add(class, dir, source string) {
	skip := func(why string) { f.skipped = append(f.skipped, ToolSkip{class, f.tool, dir, source, why}) }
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
		f.granted = append(f.granted, ToolDir{class, f.tool, r, source})
	}
}

// opt is for conventional locations of tools that may not be installed: a
// missing one is silent, not a skip.
func (f *finder) opt(class, dir, source string) {
	if _, err := os.Stat(dir); err == nil {
		f.add(class, dir, source)
	}
}

// first is the first output line of the tool's own query; "" when the query
// fails (a failure is reported).
func (f *finder) first(class, tool string, args ...string) (line, source string) {
	bin, err := f.pr.LookPath(tool)
	if err != nil {
		return "", ""
	}
	source = tool + " " + strings.Join(args, " ")
	out, err := f.pr.Run(f.ctx, bin, args...)
	if err != nil {
		f.skipped = append(f.skipped, ToolSkip{class, f.tool, "", source, "query failed: " + err.Error()})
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

func (f *finder) brew() {
	if p, src := f.first("brew", "brew", "--prefix"); p != "" {
		for _, sub := range []string{"Cellar", "opt", "bin"} {
			f.add("brew", filepath.Join(p, sub), src)
		}
	}
}

func (f *finder) goroot() {
	if p, src := f.first("go", "go", "env", "GOROOT"); p != "" {
		// GOMODCACHE and GOCACHE are not granted: sessions get foreman's own
		// warm clones of them (D-178), never the host caches.
		f.add("go", p, src)
	}
}

func (f *finder) rust() {
	if p, src := f.first("rust", "rustup", "show", "home"); p != "" {
		// The rustup home holds settings.toml (the default toolchain) next to
		// toolchains/; it has no credentials, unlike the cargo home. The cargo
		// home itself is never granted: CARGO_HOME is the warm cache (D-346).
		f.add("rust", p, src)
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
}

func (f *finder) uvPython() {
	if p, src := f.first("python", "uv", "python", "dir"); p != "" {
		// Interpreters uv installed; UV_CACHE_DIR is foreman's (D-178 6).
		f.add("python", p, src)
	}
}

func (f *finder) pyenv() {
	if p, src := f.first("python", "pyenv", "root"); p != "" {
		for _, sub := range []string{"versions", "shims"} {
			f.add("python", filepath.Join(p, sub), src)
		}
	}
}
