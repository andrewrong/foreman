package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// A language warm-up (D-135) runs the profile's commands in the root with the
// profile's cache variables pointing into the staged master; a failing one is
// reported but does not fail the warm-up; the run then gets a clone of that
// cache in its own directory, and its command starts in the root directory.
func TestLangWarmFillsCacheAndRunClonesIt(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src, run, bin := filepath.Join(root, "cache"), filepath.Join(root, "src"), filepath.Join(root, "run"), filepath.Join(root, "bin")
	for _, d := range []string{master, filepath.Join(src, "web"), run, bin, filepath.Join(root, "db")} {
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
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: []LangWarm{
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

// The language warm-up runs project dependency code, so without a launcher that
// sandboxes (or the test pass-through) nothing runs: the languages fail with a
// reason, and the cache of the others is still built.
func TestLangWarmNeverRunsOutsideSandbox(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src, marker := filepath.Join(root, "cache"), filepath.Join(root, "src"), filepath.Join(root, "ran")
	for _, d := range []string{master, src} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	lw := []LangWarm{{Lang: "typescript", Dir: ".", Commands: [][]string{{"sh", "-c", "touch " + marker}}}}
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: "/usr/bin:/bin", Langs: lw})
	if err != nil || !res.Warmed || len(res.LangFailed) != 1 || !strings.Contains(res.LangFailed[0], "needs the sandbox launcher") {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the language command ran outside the sandbox")
	}
}

// The srt policy of a warm-up writes only the checkout, the run directory and the
// language cache directories of the root inside the staging directory.
func TestLangWarmPolicyWritesOnlyCheckoutAndStage(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	src, stage := filepath.Join(root, "src"), filepath.Join(root, "stage")
	for _, d := range []string{src, stage, filepath.Join(stage, "uv"), filepath.Join(root, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	w := Warm{Src: src, Langs: []LangWarm{{Lang: "python", Caches: map[string]string{"UV_CACHE_DIR": "uv"}}},
		Sandbox: &LangSandbox{Launcher: Launcher{SrtPath: "/bin/true"}, Inputs: policy.Inputs{Path: "/usr/bin:/bin", DenyWrite: []string{filepath.Join(root, "db")},
			SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}, Families: policy.AllFamilies()}}}
	pol, cleanup, err := langPolicy(w, stage)
	if err != nil {
		t.Fatal(err)
	}
	run := pol.RunTmp()
	defer cleanup()
	raw, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Filesystem struct{ AllowWrite []string }
		Network    struct{ AllowedDomains []string }
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(rootReal(t, root), "src"), filepath.Join(rootReal(t, root), "stage", "uv"), rootReal(t, run)}
	slices.Sort(want)
	// D-621: the session's own standard streams and diff's temp file are
	// writable in every macOS policy; they are not the warm-up's directories.
	s.Filesystem.AllowWrite = slices.DeleteFunc(s.Filesystem.AllowWrite, func(p string) bool {
		return p == "/dev/fd" || filepath.Base(p) == "diff.????????"
	})
	if !slices.Equal(s.Filesystem.AllowWrite, want) || len(s.Network.AllowedDomains) == 0 {
		t.Errorf("allowWrite %v, want %v; hosts %v", s.Filesystem.AllowWrite, want, s.Network.AllowedDomains)
	}
	if pol.LangCache("uv") != filepath.Join(rootReal(t, stage), "uv") || len(pol.RunTmp()) > 70 {
		t.Errorf("caches at %s, run dir %s", pol.LangCache("uv"), run)
	}
}

func rootReal(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
