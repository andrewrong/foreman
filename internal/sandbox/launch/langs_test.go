package launch

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// A language warm-up (D-135) runs the profile's commands in the root with the
// profile's cache variables pointing into the staged master; a failing one is
// reported but does not fail the warm-up; the run then gets a clone of that
// cache in its own directory, and its command starts in the root directory.
func TestLangWarmFillsCacheAndRunClonesIt(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp("/tmp", "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src, run, bin := filepath.Join(root, "cache"), filepath.Join(root, "src"), filepath.Join(root, "run"), filepath.Join(root, "bin")
	for _, d := range []string{master, filepath.Join(src, "web"), run, bin} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// A package manager stand-in: writes a file into its cache directory.
	tool := "#!/bin/sh\necho \"$1 in $(basename \"$PWD\")\" > \"$FAKE_STORE/installed\"\n"
	if err := os.WriteFile(filepath.Join(bin, "fakepm"), []byte(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + ":/usr/bin:/bin"
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Langs: []LangWarm{
		{Lang: "typescript", Dir: "web", Caches: map[string]string{"FAKE_STORE": "fake-store"}, Commands: [][]string{{"fakepm", "install"}}},
		{Lang: "python", Dir: ".", Caches: map[string]string{"UV_CACHE_DIR": "uv"}, Commands: [][]string{{"no-such-tool", "sync"}}},
	}})
	if err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v (a failing language must not fail the warm-up)", res, err)
	}
	if len(res.LangFailed) != 1 || !strings.HasPrefix(res.LangFailed[0], "python .: ") {
		t.Errorf("failed languages %q", res.LangFailed)
	}
	if notes := WarmNotes(master); !strings.HasPrefix(notes["python"], "python .: ") || notes["typescript"] != "" {
		t.Errorf("recorded failures %q", notes)
	}
	if !WarmCacheHas(master, "") || !WarmCacheHas(master, "fake-store") || WarmCacheHas(master, "npm") {
		t.Error("WarmCacheHas disagrees with what was warmed")
	}
	got, err := os.ReadFile(filepath.Join(master, "warm", "fake-store", "installed"))
	if err != nil || strings.TrimSpace(string(got)) != "install in web" {
		t.Fatalf("language cache holds %q, %v", got, err)
	}

	pol, err := policy.New(policy.Inputs{SessionRepo: src, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master}, Path: path,
		LangCaches: map[string]string{"FAKE_STORE": "fake-store", "UV_CACHE_DIR": "uv"},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ex, err := Launcher{PassThrough: true}.Run(context.Background(), pol,
		[]string{"sh", "-c", `echo "dir=$(basename "$PWD") store=$FAKE_STORE uv=$UV_CACHE_DIR"; cat "$FAKE_STORE/installed"`},
		IO{Stdout: &out, Stderr: &out, Dir: "web"})
	if err != nil || ex.Code != 0 {
		t.Fatalf("run = %+v, %v\n%s", ex, err, out.String())
	}
	want := "dir=web store=" + pol.LangCache("fake-store") + " uv=" + pol.LangCache("uv") + "\ninstall in web\n"
	if out.String() != want {
		t.Errorf("run output %q, want %q (clone of the warm cache, started in web/)", out.String(), want)
	}
	if _, err := os.Stat(pol.LangCache("uv")); err != nil {
		t.Errorf("a cache the master was not warmed for must start as an empty directory: %v", err)
	}
	if _, err := (Launcher{PassThrough: true}).Run(context.Background(), pol, []string{"true"}, IO{Dir: "../outside"}); err == nil {
		t.Error("a working directory outside the repo must be refused")
	}
}

// The facts read from a checkout: the package manager of a root (or of the
// workspace it sits in), the optional tools a root declares, and the tools
// mise.toml names (the alias form counts under its last element).
func TestLangFactsFromCheckout(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	files := map[string]string{
		"package.json":        `{"packageManager": "pnpm@9.1.0"}`,
		"web/package.json":    `{"devDependencies": {"eslint": "9"}}`,
		"web/ui/package.json": `{"packageManager": "yarn@4.0.0"}`,
		"lone/package.json":   `{}`,
		"py/pyproject.toml":   "[project]\nname = \"x\"\ndependencies = [\"requests>=2\", \"ruff\"]\n[dependency-groups]\ndev = [\"pytest[extra]>=8\"]\n[tool.ruff]\nline-length = 100\n",
		"mise.toml":           "[env]\nFOO = \"1\"\n\n[tools]\ngo = \"1.27\"\nnode = \"22\"\n\"aqua:astral-sh/uv\" = \"latest\"\n\n[settings]\nuv = 1\n",
	}
	for n, c := range files {
		p := filepath.Join(repo, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(c), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for dir, want := range map[string]string{".": "pnpm", "web": "pnpm", "web/ui": "yarn", "lone": "pnpm", "nowhere": "pnpm"} {
		if got := PackageManager(repo, dir); got != want {
			t.Errorf("PackageManager(%s) = %s, want %s", dir, got, want)
		}
	}
	if got := PackageManager(t.TempDir(), "web"); got != "npm" {
		t.Errorf("default package manager %s", got)
	}
	for _, c := range []struct {
		dir, kind, tool string
		want            bool
	}{
		{"web", "package.json", "eslint", true}, {"web", "package.json", "vitest", false},
		{"py", "pyproject", "ruff", true}, {"py", "pyproject", "pytest", true}, {"py", "pyproject", "requests", true},
		{"py", "pyproject", "mypy", false}, {"nowhere", "pyproject", "ruff", false},
	} {
		if got := DeclaresTool(repo, c.dir, c.kind, c.tool); got != c.want {
			t.Errorf("DeclaresTool(%s, %s, %s) = %v", c.dir, c.kind, c.tool, got)
		}
	}
	tools := DeclaredTools(repo)
	for tool, want := range map[string]bool{"go": true, "node": true, "uv": true, "FOO": false, "settings": false} {
		if tools[tool] != want {
			t.Errorf("DeclaredTools[%s] = %v", tool, tools[tool])
		}
	}
	if got := DeclaredTools(t.TempDir()); got == nil || len(got) != 0 {
		t.Errorf("no mise.toml: %v, want an empty non-nil set", got)
	}
}
