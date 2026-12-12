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

// test:tooldirs-discovered-are-granted (D-383): each tool's directories come
// from the tool's own answer, are granted read-only through ReadPaths, and
// reach the sandbox allowRead list; no grant is a writable one; no cache
// directory is among them.
func TestTooldirsDiscoveredAreGranted(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	brew, goroot := fx.p("tc/brew"), fx.p("tc/goroot")
	rustup, uvpy, pyenv := fx.p("tc/rustup"), fx.p("tc/uvpy"), fx.p("tc/pyenv")
	mkdirs(t, brew+"/Cellar", brew+"/opt", brew+"/bin", goroot, rustup, uvpy, pyenv+"/versions", pyenv+"/shims",
		h+"/.nvm/versions", fx.p("tc/volta")+"/tools", fx.p("tc/mise/installs/uv/1/bin"))
	uvbin := fx.p("tc/mise/installs/uv/1/bin") + "/uv"
	if err := os.WriteFile(uvbin, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	f := &fakeTools{
		bins: map[string]string{"brew": "/b/brew", "go": "/b/go", "rustup": "/b/rustup", "node": "/b/node", "uv": uvbin, "pyenv": "/b/pyenv"},
		answers: map[string]string{
			"/b/brew --prefix": brew + "\n", "/b/go env GOROOT": goroot + "\n",
			"/b/rustup show home": rustup + "\n", uvbin + " python dir": uvpy + "\n", "/b/pyenv root": pyenv + "\n",
		},
		env: map[string]string{"VOLTA_HOME": fx.p("tc/volta")},
	}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(h), []string{"brew", "go", "rustup", "node", "uv", "pyenv"}, nil)
	want := []string{
		brew + "/Cellar", brew + "/opt", brew + "/bin", goroot, rustup, uvpy, pyenv + "/versions", pyenv + "/shims",
		h + "/.nvm/versions", fx.p("tc/volta") + "/tools", fx.p("tc/mise/installs/uv/1"),
	}
	got := dirsOf(granted)
	for _, w := range want {
		if !slices.Contains(got, w) {
			t.Errorf("not granted: %s (granted %v, skipped %v)", w, got, skipped)
		}
	}
	for _, d := range granted {
		if d.Class == "" || d.Source == "" || d.Tool == "" {
			t.Errorf("grant %+v has no class, tool or source", d)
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
	mkdirs(t, h+"/.ssh/py", h+"/.cargo/registry", fx.p("tc/ok"), h+"/secrets/cache")
	f := &fakeTools{
		bins: map[string]string{"uv": "/b/uv", "rustup": "/b/rustup", "go": "/b/go", "brew": "/b/brew"},
		answers: map[string]string{
			"/b/uv python dir":    h + "/.ssh/py\n", // inside a secret dir
			"/b/go env GOROOT":    h + "\n",         // covers every secret dir
			"/b/rustup show home": h + "/.cargo\n",  // covers ~/.cargo/credentials*
			"/b/brew --prefix":    h + "/secrets/cache\n",
		},
	}
	secrets := []string{h + "/secrets"}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(h), []string{"uv", "rustup", "go", "brew"}, secrets)
	got := dirsOf(granted)
	for _, no := range []string{h + "/.ssh/py", h, h + "/.cargo", h + "/secrets/cache"} {
		if slices.Contains(got, no) {
			t.Errorf("granted %s", no)
		}
	}
	refused := 0
	for _, s := range skipped {
		if strings.Contains(s.Reason, "secret") {
			refused++
			if s.Dir == "" || s.Source == "" || s.Tool == "" {
				t.Errorf("refusal %+v does not name tool, dir and source", s)
			}
		}
	}
	if refused < 3 {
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
// missing or relative directory is skipped with a reason.
func TestTooldirsAbsentToolSkipped(t *testing.T) {
	fx := newFixture(t)
	f := &fakeTools{bins: map[string]string{"uv": "/b/uv", "pyenv": "/b/pyenv"}, answers: map[string]string{
		"/b/uv python dir": fx.p("tc/gone") + "\n", "/b/pyenv root": "relative/dir\n",
	}}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(fx.p("h")), []string{"uv", "pyenv", "go", "cargo"}, nil)
	if len(granted) != 0 {
		t.Errorf("granted %v", granted)
	}
	for _, q := range f.asked {
		if !strings.HasPrefix(q, "/b/uv ") && !strings.HasPrefix(q, "/b/pyenv ") {
			t.Errorf("asked an absent tool: %s", q)
		}
	}
	if len(skipped) < 2 {
		t.Errorf("skips not reported: %+v", skipped)
	}
}

// test:tooldirs-logged-from-real-tools (D-383): the grant store with the real
// prober asks real executables (a fake uv on PATH), grants what they answer to
// the project that uses uv, logs it once with project, tool and source, and
// logs a refusal for a directory inside the owner's credentials instead of
// granting it.
func TestTooldirsLoggedFromRealTools(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	uvPy, pyenvRoot := fx.p("tc/uvpy"), h+"/.ssh/pyenv"
	mkdirs(t, uvPy, pyenvRoot+"/versions", fx.p("bin"))
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(fx.p("bin"), name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("uv", "case \"$*\" in 'python dir') echo "+uvPy+";; esac\n")
	write("pyenv", "echo "+pyenvRoot+"\n")
	t.Setenv("PATH", fx.p("bin"))
	var buf bytes.Buffer
	g := NewToolGrants(slog.New(slog.NewTextHandler(&buf, nil)), SystemProber(h), nil)
	g.Refresh(context.Background(), "alpha", memTree(map[string]string{"uv.lock": ""}), [][]string{{"pyenv", "versions"}})
	paths := g.Paths("alpha")
	if !slices.Contains(paths, uvPy) || slices.Contains(paths, pyenvRoot+"/versions") || len(g.Paths("beta")) != 0 {
		t.Errorf("granted %v", paths)
	}
	out := buf.String()
	if n := strings.Count(out, "dir="+uvPy); n != 1 || !strings.Contains(out, "project=alpha") || !strings.Contains(out, "tool=uv") || !strings.Contains(out, "source=\"uv python dir\"") {
		t.Errorf("uv python dir logged %d times or without project/tool/source:\n%s", n, out)
	}
	if !strings.Contains(out, "not granted") || !strings.Contains(out, pyenvRoot) {
		t.Errorf("refusal not logged:\n%s", out)
	}
}

// test:tooldirs-mise-shim-refused (D-383): a tool that resolves to a mise
// shim is not granted (that would hand out the directory of the mise binary,
// which cannot run the shim without the owner's global config); it is
// reported as skipped, telling the project to declare the tool in mise.toml.
func TestTooldirsMiseShimRefused(t *testing.T) {
	fx := newFixture(t)
	mise := fx.p("tc/bin/mise")
	mkdirs(t, fx.p("tc/bin"), fx.p("tc/mise/shims"))
	if err := os.WriteFile(mise, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	shim := fx.p("tc/mise/shims/golangci-lint")
	if err := os.Symlink(mise, shim); err != nil {
		t.Fatal(err)
	}
	f := &fakeTools{bins: map[string]string{"golangci-lint": shim}}
	granted, skipped := DiscoverToolDirs(context.Background(), f.prober(fx.p("h")), []string{"golangci-lint"}, nil)
	if len(granted) != 0 {
		t.Errorf("a mise shim granted the mise binary directory: %v", granted)
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0].Reason, "mise.toml") {
		t.Errorf("shim not reported with the fix: %+v", skipped)
	}
}
