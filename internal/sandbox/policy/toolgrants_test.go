package policy

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// memTree is a ToolTree over a map of path to content.
func memTree(files map[string]string) ToolTree {
	var names []string
	for n := range files {
		names = append(names, n)
	}
	return ToolTree{Files: names, Read: func(p string) (string, error) {
		if c, ok := files[p]; ok {
			return c, nil
		}
		return "", os.ErrNotExist
	}}
}

func usesOf(us []ToolUse) map[string]string {
	m := map[string]string{}
	for _, u := range us {
		m[u.Tool] = u.Source
		if u.Mise {
			m[u.Tool] += " (mise)"
		}
	}
	return m
}

// test:tooldirs-project-tool-set (D-383): a project's tool set comes from its
// mise.toml and .tool-versions, its l0 and ci commands, the toolchain files
// of any root (package.json and lockfiles, go.mod, Cargo.toml, pyproject,
// Makefile, justfile) and its pre-commit hooks, each with the source that named
// it; a tool mise manages is marked, never resolved by us.
func TestTooldirsProjectToolSet(t *testing.T) {
	tree := memTree(map[string]string{
		"mise.toml":                   "[tools]\ngo = \"1.27\"\n\"aqua:gitleaks/gitleaks\" = \"8\"\nnode = \"24\"\n",
		".tool-versions":              "uv 0.12.1\n",
		"sdk/typescript/package.json": "{}",
		"sdk/typescript/bun.lock":     "",
		"Cargo.toml":                  "",
		"go.mod":                      "",
		"Makefile":                    "",
		"justfile":                    "",
		".pre-commit-config.yaml":     "repos:\n- hooks:\n  - id: shellcheck\n  - id: gitleaks\n",
		"README.md":                   "",
	})
	cmds := [][]string{
		{"go", "vet", "./..."},
		{"mise", "exec", "--", "golangci-lint", "run"},
		{"sh", "-c", "gofmt -l . && pytest -q | tee out"},
		{"FOO=1", "npx", "tsc"},
		{"cd", "x"}, {"./scripts/run.sh"},
	}
	got := usesOf(ToolUses(tree, cmds))
	want := map[string]string{
		"go": "mise.toml (mise)", "gitleaks": "mise.toml (mise)", "node": "mise.toml (mise)", "uv": ".tool-versions (mise)",
		"bun": "sdk/typescript/bun.lock", "cargo": "Cargo.toml", "make": "Makefile", "just": "justfile",
		"shellcheck": ".pre-commit-config.yaml", "golangci-lint": "command mise exec", "gofmt": "command sh -c",
		"pytest": "command sh -c", "npx": "command npx (mise)",
	}
	for tool, src := range want {
		if got[tool] != src {
			t.Errorf("tool %s: source %q, want %q (all: %v)", tool, got[tool], src, got)
		}
	}
	for _, no := range []string{"cd", "./scripts/run.sh", "sh", "mise", "FOO=1", "tee"} {
		if _, ok := got[no]; ok {
			t.Errorf("%s is in the tool set", no)
		}
	}
}

func grantFixture(t *testing.T) (*ToolGrants, *bytes.Buffer, string, string) {
	t.Helper()
	fx := newFixture(t)
	h := fx.p("h")
	goroot, bin, gobin := fx.p("tc/goroot"), fx.p("tc/bin"), fx.p("tc/gobin")
	mkdirs(t, h, goroot, bin, gobin)
	f := &fakeTools{
		bins:    map[string]string{"go": gobin + "/go", "gitleaks": bin + "/gitleaks", "uv": bin + "/uv"},
		answers: map[string]string{gobin + "/go env GOROOT": goroot + "\n", bin + "/uv python dir": bin + "\n"},
	}
	for _, n := range []string{"go", "gitleaks", "uv"} {
		dir := bin
		if n == "go" {
			dir = gobin
		}
		if err := os.WriteFile(filepath.Join(dir, n), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	return NewToolGrants(slog.New(slog.NewTextHandler(&buf, nil)), f.prober(h), nil), &buf, goroot, bin
}

// test:tooldirs-per-project-grants (D-383): every project gets only the
// directories of its own tools, logged once each with project, tool and
// source; a changed toolchain file (a lockfile, mise.toml) recomputes the set
// and logs only what is new; an unchanged one logs nothing; the grants reach
// the policy of the next Run through Inputs.LiveReads without a restart.
func TestTooldirsPerProjectGrants(t *testing.T) {
	ctx := context.Background()
	g, buf, goroot, bin := grantFixture(t)
	g.Refresh(ctx, "alpha", memTree(map[string]string{"go.mod": ""}), nil)
	g.Refresh(ctx, "beta", memTree(map[string]string{"pyproject.toml": ""}), [][]string{{"gitleaks", "detect"}})
	if p := g.Paths("alpha"); !slices.Contains(p, goroot) || slices.Contains(p, bin) {
		t.Errorf("alpha grants %v", p)
	}
	if p := g.Paths("beta"); !slices.Contains(p, bin) || len(p) != 1 {
		t.Errorf("beta grants %v (gitleaks and uv bin dir, no goroot)", p)
	}
	out := buf.String()
	for _, w := range []string{"project=alpha", "tool=go", "source=\"go env GOROOT\"", "via=go.mod", "project=beta", "tool=gitleaks", "via=\"command gitleaks\""} {
		if !strings.Contains(out, w) {
			t.Errorf("log lacks %s:\n%s", w, out)
		}
	}
	buf.Reset()
	g.Refresh(ctx, "alpha", memTree(map[string]string{"go.mod": ""}), nil)
	if buf.Len() != 0 {
		t.Errorf("an unchanged toolchain logged again:\n%s", buf.String())
	}
	g.Refresh(ctx, "alpha", memTree(map[string]string{"go.mod": "", "pyproject.toml": ""}), nil)
	if n := strings.Count(buf.String(), "toolchain directory"); n != 1 || !strings.Contains(buf.String(), "tool=uv") {
		t.Errorf("only the new uv grant is logged once:\n%s", buf.String())
	}
	if !slices.Contains(g.Paths("alpha"), bin) {
		t.Errorf("alpha after the change: %v", g.Paths("alpha"))
	}
	fx := newFixture(t)
	in := fx.in
	in.LiveReads = func() []string { return g.Paths("alpha") }
	pol := mustNew(t, in)
	if !slices.Contains(pol.AllowReadPaths(), bin) {
		t.Errorf("the next policy does not read %s: %v", bin, pol.AllowReadPaths())
	}
}

// test:tooldirs-acceptance-programs (D-383): a program an acceptance item
// names is granted when the draft is admitted, before its first run.
func TestTooldirsAcceptancePrograms(t *testing.T) {
	g, buf, _, bin := grantFixture(t)
	g.AddPrograms(context.Background(), "alpha", "acceptance R-1", []string{"gitleaks", "no-such-tool"})
	if !slices.Contains(g.Paths("alpha"), bin) {
		t.Errorf("grants %v", g.Paths("alpha"))
	}
	if !strings.Contains(buf.String(), "via=\"acceptance R-1\"") {
		t.Errorf("log lacks the source:\n%s", buf.String())
	}
}

// test:tooldirs-caches-not-granted (D-383): the tools' own caches (npm, uv,
// cargo registry, go) are foreman's warm per-project ones (D-135, D-178), so no
// host cache directory is granted and nothing is downloaded twice.
func TestTooldirsCachesNotGranted(t *testing.T) {
	fx := newFixture(t)
	h := fx.p("h")
	npmc, uvc, goc := fx.p("tc/npm"), fx.p("tc/uvcache"), fx.p("tc/gocache")
	mkdirs(t, npmc, uvc, goc, h+"/.cargo/registry", fx.p("tc/py"))
	f := &fakeTools{
		bins: map[string]string{"npm": "/b/npm", "uv": "/b/uv", "go": "/b/go", "rustup": "/b/rustup"},
		answers: map[string]string{
			"/b/npm config get cache": npmc + "\n", "/b/uv cache dir": uvc + "\n", "/b/go env GOCACHE": goc + "\n",
			"/b/uv python dir": fx.p("tc/py") + "\n", "/b/rustup show home": h + "/.cargo/registry\n",
		},
	}
	granted, _ := DiscoverToolDirs(context.Background(), f.prober(h), []string{"npm", "uv", "go", "cargo", "rustup"}, nil)
	got := dirsOf(granted)
	for _, no := range []string{npmc, uvc, goc, h + "/.cargo"} {
		if slices.Contains(got, no) {
			t.Errorf("cache or cargo dir granted: %s", no)
		}
	}
	for _, q := range f.asked {
		if strings.Contains(q, "cache") {
			t.Errorf("a cache directory was asked for: %s", q)
		}
	}
	if !slices.Contains(got, fx.p("tc/py")) {
		t.Errorf("uv python dir missing: %v", got)
	}
}
