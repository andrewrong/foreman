package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/andrewrong/foreman/internal/testkit"
)

// shardOwners maps every package to the shard of the workflow matrix that runs it.
func shardOwners(t *testing.T, root string) map[string]string {
	t.Helper()
	wf, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`shard: \[([^\]]+)\]`).FindStringSubmatch(string(wf))
	if m == nil {
		t.Fatal("no shard matrix in .github/workflows/test.yml")
	}
	owner := map[string]string{}
	for _, shard := range strings.Split(m[1], ",") {
		shard = strings.TrimSpace(shard)
		cmd := exec.Command("bash", filepath.Join(root, "tools", "ci", "shard-packages.sh"), shard)
		cmd.Dir = root
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("shard %s: %v", shard, err)
		}
		for _, pkg := range strings.Fields(string(out)) {
			if prev, dup := owner[pkg]; dup {
				t.Errorf("%s is in shards %s and %s", pkg, prev, shard)
			}
			owner[pkg] = shard
		}
	}
	return owner
}

// TestCiShardOneHeavyPackageEach is D-627: each heavy package has a runner that
// no other heavy package shares, and no package is left out of the matrix.
func TestCiShardOneHeavyPackageEach(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	owner := shardOwners(t, root)
	list := exec.Command("go", "list", "./...")
	list.Dir = root
	out, err := list.Output()
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range strings.Fields(string(out)) {
		if owner[pkg] == "" {
			t.Errorf("%s is in no shard", pkg)
		}
	}
	heavy := map[string]string{} // shard -> heavy package
	for _, p := range []string{"internal/app", "internal/app/e2e", "internal/app/e2e/merge", "internal/app/e2e/retry",
		"internal/app/e2e/loop", "internal/app/e2e/notice", "internal/app/e2e/bpfault", "internal/app/e2e/bpsession"} {
		shard := owner["github.com/andrewrong/foreman/"+p]
		if shard == "" {
			t.Errorf("%s is in no shard", p)
			continue
		}
		if prev := heavy[shard]; prev != "" {
			t.Errorf("shard %s runs both %s and %s", shard, prev, p)
		}
		heavy[shard] = p
	}
}

// TestCiWebScope is D-627: tools/ci/web-changed.sh says "false" only when the
// commits over origin/dev/v1 touch nothing the web output depends on; whenever
// it cannot tell, it says "true".
func TestCiWebScope(t *testing.T) {
	t.Parallel()
	script := filepath.Join(repoRoot(t), "tools", "ci", "web-changed.sh")
	run := func(t *testing.T, dir string) string {
		t.Helper()
		cmd := exec.Command("bash", script)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("web-changed.sh: %v", err)
		}
		return strings.TrimSpace(string(out))
	}
	// newRepo has one commit that origin/dev/v1 points at.
	newRepo := func(t *testing.T) string {
		t.Helper()
		dir := t.TempDir()
		testkit.InitRepo(t, dir)
		testkit.WriteFile(t, filepath.Join(dir, "web", "src", "old.ts"), "export const old = 1\n")
		testkit.CommitAll(t, dir, "base")
		testkit.Git(t, dir, "update-ref", "refs/remotes/origin/dev/v1", "HEAD")
		return dir
	}
	change := func(t *testing.T, dir string, paths ...string) {
		t.Helper()
		for _, p := range paths {
			testkit.WriteFile(t, filepath.Join(dir, p), p+"\n")
		}
		testkit.CommitAll(t, dir, "change")
	}
	for _, c := range []struct {
		name  string
		paths []string
		want  string
	}{
		{"go and docs only", []string{"internal/web/server.go", "docs/web/notes.md", "spec/decisions.yaml"}, "false"},
		{"web source", []string{"web/src/App.tsx"}, "true"},
		{"lockfile", []string{"web/pnpm-lock.yaml"}, "true"},
		{"contracts", []string{"contracts/api.yaml"}, "true"},
		{"root pnpm workspace", []string{"pnpm-workspace.yaml"}, "true"},
		{"root package.json", []string{"package.json"}, "true"},
		{"the workflow", []string{".github/workflows/test.yml"}, "true"},
		{"the scope script", []string{"tools/ci/web-changed.sh"}, "true"},
		{"git attributes", []string{".gitattributes"}, "true"},
		{"one of many", []string{"internal/x.go", "web/index.html"}, "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			dir := newRepo(t)
			change(t, dir, c.paths...)
			if got := run(t, dir); got != c.want {
				t.Errorf("%v: got %q, want %q", c.paths, got, c.want)
			}
		})
	}
	t.Run("an earlier commit of the push", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		change(t, dir, "web/src/a.ts")
		change(t, dir, "docs/a.md")
		if got := run(t, dir); got != "true" {
			t.Errorf("got %q, want true", got)
		}
	})
	t.Run("moved out of web", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		testkit.WriteFile(t, filepath.Join(dir, "docs", "keep"), "x\n")
		testkit.Git(t, dir, "mv", "web/src/old.ts", "docs/old.ts")
		testkit.CommitAll(t, dir, "move")
		if got := run(t, dir); got != "true" {
			t.Errorf("got %q, want true", got)
		}
	})
	t.Run("no base ref", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		change(t, dir, "docs/a.md")
		testkit.Git(t, dir, "update-ref", "-d", "refs/remotes/origin/dev/v1")
		if got := run(t, dir); got != "true" {
			t.Errorf("got %q, want true", got)
		}
	})
	t.Run("unrelated base", func(t *testing.T) {
		t.Parallel()
		dir := newRepo(t)
		testkit.Git(t, dir, "checkout", "-q", "--orphan", "other")
		change(t, dir, "docs/a.md")
		if got := run(t, dir); got != "true" {
			t.Errorf("got %q, want true", got)
		}
	})
	t.Run("nothing over the base", func(t *testing.T) {
		t.Parallel()
		if got := run(t, newRepo(t)); got != "true" {
			t.Errorf("got %q, want true", got)
		}
	})
}

type wfStep struct {
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	If   string            `yaml:"if"`
	With map[string]string `yaml:"with"`
}

// TestCiWebJobSkipsAndCaches is D-627: the web job itself always runs (the
// aggregate "test" job needs its success); only build, browser install and
// uicheck depend on the scope step, and the browser is cached by the
// playwright version web/package.json pins.
func TestCiWebJobSkipsAndCaches(t *testing.T) {
	t.Parallel()
	root := repoRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, ".github", "workflows", "test.yml"))
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct {
			If    string   `yaml:"if"`
			Steps []wfStep `yaml:"steps"`
		} `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &wf); err != nil {
		t.Fatal(err)
	}
	web := wf.Jobs["web"]
	if web.If != "" {
		t.Errorf("job web has if %q: a skipped job fails the aggregate test job", web.If)
	}
	checkScopedSteps(t, web.Steps)
	var scope, version, history, cache bool
	for _, s := range web.Steps {
		history = history || strings.HasPrefix(s.Uses, "actions/checkout@") && s.With["fetch-depth"] == "0"
		scope = scope || s.ID == "scope" && strings.Contains(s.Run, "tools/ci/web-changed.sh")
		version = version || s.ID == "playwright" && printsPlaywrightVersion(t, root, s.Run)
		cache = cache || strings.HasPrefix(s.Uses, "actions/cache@") && s.With["path"] == "~/.cache/ms-playwright" &&
			strings.Contains(s.With["key"], "steps.playwright.outputs.version")
	}
	for what, ok := range map[string]bool{"full-history checkout": history, "scope step": scope,
		"playwright version step": version, "browser cache keyed on the version": cache} {
		if !ok {
			t.Errorf("job web: no %s", what)
		}
	}
}

// checkScopedSteps requires build, browser install and uicheck to depend on the
// scope step, and the other pnpm steps to run always.
func checkScopedSteps(t *testing.T, steps []wfStep) {
	t.Helper()
	const full = "steps.scope.outputs.run != 'false'"
	for _, cmd := range []string{"pnpm build", "pnpm uicheck", "playwright-core install"} {
		i := slices.IndexFunc(steps, func(s wfStep) bool { return strings.Contains(s.Run, cmd) })
		if i < 0 {
			t.Errorf("job web has no step running %q", cmd)
		} else if steps[i].If != full {
			t.Errorf("step %q: if = %q, want %q", cmd, steps[i].If, full)
		}
	}
	for _, cmd := range []string{"pnpm install", "pnpm typecheck", "pnpm lint", "pnpm test"} {
		i := slices.IndexFunc(steps, func(s wfStep) bool { return strings.HasPrefix(s.Run, cmd) })
		if i < 0 {
			t.Errorf("job web has no step running %q", cmd)
		} else if steps[i].If != "" {
			t.Errorf("step %q must always run, has if %q", cmd, steps[i].If)
		}
	}
}

// printsPlaywrightVersion runs the step's script in web/ and checks its output
// is the playwright-core version web/package.json pins.
func printsPlaywrightVersion(t *testing.T, root, script string) bool {
	t.Helper()
	out := filepath.Join(t.TempDir(), "output")
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = filepath.Join(root, "web")
	cmd.Env = append(os.Environ(), "GITHUB_OUTPUT="+out)
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("playwright version step: %v: %s", err, b)
	}
	pinned := regexp.MustCompile(`"playwright-core": "([^"]+)"`).FindSubmatch([]byte(testkit.ReadFile(t, filepath.Join(root, "web", "package.json"))))
	return pinned != nil && testkit.ReadFile(t, out) == "version="+string(pinned[1])+"\n"
}
