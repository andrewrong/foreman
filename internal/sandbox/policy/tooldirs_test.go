package policy

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fakeTools answers the tools' own queries (D-383) from a table keyed by the
// command line; a tool absent from bins is "not installed".
type fakeTools struct {
	bins    map[string]string // tool -> binary path
	answers map[string]string // "tool arg arg" -> stdout
	env     map[string]string
	asked   []string
}

func (f *fakeTools) prober(home string) Prober {
	return Prober{
		Home: home,
		LookPath: func(name string) (string, error) {
			if b, ok := f.bins[name]; ok {
				return b, nil
			}
			return "", exec.ErrNotFound
		},
		Run: func(_ context.Context, bin string, args ...string) (string, error) {
			key := bin + " " + strings.Join(args, " ")
			f.asked = append(f.asked, key)
			if out, ok := f.answers[key]; ok {
				return out, nil
			}
			return "", errors.New("no answer for " + key)
		},
		Getenv: func(k string) string { return f.env[k] },
	}
}

func mkdirs(t *testing.T, ds ...string) {
	t.Helper()
	for _, d := range ds {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func dirsOf(g []ToolDir) []string {
	var out []string
	for _, d := range g {
		out = append(out, d.Dir)
	}
	return out
}

// test:tooldirs-discovered-are-granted (D-383): each toolchain's directories
// come from the tool's own answer, are granted read-only through ReadPaths, and
// reach the sandbox allowRead list; no grant is a writable one.
func TestTooldirsDiscoveredAreGranted(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	brew, goroot := fx.p("tc/brew"), fx.p("tc/goroot")
	rustup, uvpy, uvcache, npmcache, pyenv := fx.p("tc/rustup"), fx.p("tc/uvpy"), fx.p("tc/uvcache"), fx.p("tc/npmcache"), fx.p("tc/pyenv")
	mkdirs(t, brew+"/Cellar", brew+"/opt", brew+"/bin", goroot, rustup, h+"/.cargo/bin", h+"/.cargo/registry",
		uvpy, uvcache, npmcache, pyenv+"/versions", pyenv+"/shims", h+"/.local/bin", h+"/.nvm/versions", fx.p("tc/volta")+"/tools")
	f := &fakeTools{
		bins: map[string]string{"brew": "/b/brew", "go": "/b/go", "rustup": "/b/rustup", "npm": "/b/npm", "uv": "/b/uv", "pyenv": "/b/pyenv"},
		answers: map[string]string{
			"/b/brew --prefix": brew + "\n", "/b/go env GOROOT": goroot + "\n",
			"/b/rustup show home": rustup + "\n", "/b/npm config get cache": npmcache + "\n",
			"/b/uv python dir": uvpy + "\n", "/b/uv cache dir": uvcache + "\n", "/b/pyenv root": pyenv + "\n",
		},
		env: map[string]string{"VOLTA_HOME": fx.p("tc/volta")},
	}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(h), nil)
	want := []string{
		brew + "/Cellar", brew + "/opt", brew + "/bin", goroot, rustup, h + "/.cargo/bin", h + "/.cargo/registry",
		npmcache, uvpy, uvcache, pyenv + "/versions", pyenv + "/shims", h + "/.local/bin", h + "/.nvm/versions", fx.p("tc/volta") + "/tools",
	}
	got := dirsOf(granted)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("not granted: %s (granted %v, skipped %v)", w, got, skipped)
		}
	}
	for _, d := range granted {
		if d.Class == "" || d.Source == "" {
			t.Errorf("grant %+v has no class or source", d)
		}
		if d.Dir == h+"/.cargo" || d.Dir == h {
			t.Errorf("the cargo or home root is granted: %s", d.Dir)
		}
	}
	in := fx.in
	in.ReadPaths = append(in.ReadPaths, got...)
	pol := mustNew(t, in)
	for _, w := range want {
		if !slices.Contains(pol.AllowReadPaths(), w) {
			t.Errorf("allowRead lacks %s", w)
		}
	}
	s := parse(t, pol)
	for _, w := range strs(s["filesystem"]["allowWrite"]) {
		if slices.Contains(want, w) {
			t.Errorf("%s is writable", w)
		}
	}
}

// test:tooldirs-secret-covering-refused (D-383): a directory a tool names is not
// granted when it covers, or lies inside, a secret directory or a denied
// path; the refusal is reported with its source and the other grants stand.
func TestTooldirsSecretCoveringRefused(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	mkdirs(t, h+"/.ssh/py", h+"/.cargo/bin", h+"/.cargo/registry", fx.p("tc/ok"), h+"/secrets/cache")
	f := &fakeTools{
		bins: map[string]string{"uv": "/b/uv", "npm": "/b/npm", "rustup": "/b/rustup"},
		answers: map[string]string{
			"/b/uv python dir":        h + "/.ssh/py\n", // inside a secret dir
			"/b/uv cache dir":         fx.p("tc/ok") + "\n",
			"/b/npm config get cache": h + "\n", // covers every secret dir
			"/b/rustup show home":     h + "/.cargo\n",
		},
	}
	secrets := []string{h + "/secrets"}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(h), secrets)
	got := dirsOf(granted)
	for _, no := range []string{h + "/.ssh/py", h, h + "/.cargo", h + "/secrets/cache"} {
		if slices.Contains(got, no) {
			t.Errorf("granted %s", no)
		}
	}
	if !slices.Contains(got, fx.p("tc/ok")) || !slices.Contains(got, h+"/.cargo/bin") {
		t.Errorf("harmless grants dropped: %v", got)
	}
	refused := 0
	for _, s := range skipped {
		if strings.Contains(s.Reason, "secret") {
			refused++
			if s.Dir == "" || s.Source == "" {
				t.Errorf("refusal %+v does not name dir and source", s)
			}
		}
	}
	if refused < 2 {
		t.Errorf("refusals reported: %+v", skipped)
	}
	// The policy itself refuses a covering grant; the discovery filter also
	// drops one that only enters a secret, which the policy would let through.
	in := fx.in
	in.ReadPaths = []string{h}
	if _, err := New(in); err == nil {
		t.Error("policy accepted a read path covering a secret directory")
	}
}

// test:tooldirs-absent-tool-skipped (D-383): a tool that is not installed
// grants nothing, is not asked, and is no error; a tool whose answer is a
// missing directory is skipped with a reason.
func TestTooldirsAbsentToolSkipped(t *testing.T) {
	fx := newFixture(t)
	f := &fakeTools{bins: map[string]string{"uv": "/b/uv"}, answers: map[string]string{
		"/b/uv python dir": fx.p("tc/gone") + "\n", "/b/uv cache dir": "relative/dir\n",
	}}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(fx.p("h")), nil)
	if len(granted) != 0 {
		t.Errorf("granted %v", granted)
	}
	for _, q := range f.asked {
		if !strings.HasPrefix(q, "/b/uv ") {
			t.Errorf("asked an absent tool: %s", q)
		}
	}
	if len(skipped) < 2 {
		t.Errorf("skips not reported: %+v", skipped)
	}
}

// test:tooldirs-logged-from-real-tools (D-383): the daemon-start call
// (DiscoverAndLog) with the real prober asks real executables (fake uv and npm
// on PATH), returns the dirs the session policy takes as read paths, logs each
// granted dir once with class and source, and logs a refusal for a directory
// inside the owner's credentials instead of granting it.
func TestTooldirsLoggedFromRealTools(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	uvPy, uvCache, npmCache := fx.p("tc/uvpy"), fx.p("tc/uvcache"), h+"/.ssh/npm"
	mkdirs(t, uvPy, uvCache, npmCache, fx.p("bin"))
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(fx.p("bin"), name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("uv", "case \"$*\" in 'python dir') echo "+uvPy+";; 'cache dir') echo "+uvCache+";; esac\n")
	write("npm", "echo "+npmCache+"\n")
	t.Setenv("PATH", fx.p("bin"))
	var buf bytes.Buffer
	got := DiscoverAndLog(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)), SystemProber(h), nil)
	paths := ToolDirPaths(got)
	if !slices.Contains(paths, uvPy) || !slices.Contains(paths, uvCache) || slices.Contains(paths, npmCache) {
		t.Errorf("granted %v", paths)
	}
	out := buf.String()
	if n := strings.Count(out, "dir="+uvPy); n != 1 || !strings.Contains(out, "class=python") || !strings.Contains(out, "source=\"uv python dir\"") {
		t.Errorf("uv python dir logged %d times or without class/source:\n%s", n, out)
	}
	if !strings.Contains(out, "not granted") || !strings.Contains(out, npmCache) {
		t.Errorf("refusal not logged:\n%s", out)
	}
}
