package loop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// lintScenario is a scenario whose project lints with a fake golangci-lint.
// The fake appends one line per run to log: its cache directory, what the
// warm-up's entry in it says, and its arguments. The warm-up's run (told apart
// by --issues-exit-code=0) writes that entry and exits with warmExit; any other
// run writes a file of its own.
func lintScenario(t *testing.T, warmExit string, command func(c *app.Config, argv []string)) (*Scenario, string) {
	t.Helper()
	bin := t.TempDir()
	log := filepath.Join(bin, "lint.log")
	script := `#!/bin/sh
c="$GOLANGCI_LINT_CACHE"
echo "cache=$c seen=$(cat "$c/entry" 2>/dev/null) args=$*" >>'` + log + `'
case "$*" in
*--issues-exit-code=0*) mkdir -p "$c" && echo warm >"$c/entry"; exit ` + warmExit + ` ;;
*) mkdir -p "$c" && echo session >"$c/session" ;;
esac
`
	testkit.WriteFile(t, filepath.Join(bin, "golangci-lint"), script)
	if err := os.Chmod(filepath.Join(bin, "golangci-lint"), 0o700); err != nil {
		t.Fatal(err)
	}
	s := NewScenarioTuned(t, Seed, func(c *app.Config) {
		c.Path = bin + ":" + c.Path
		command(c, []string{"golangci-lint", "run", "./..."})
	})
	s.F.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves")
	if c := s.App.WarmCache(context.Background(), s.Cfg); !c.OK {
		t.Fatalf("warm: %v", c)
	}
	return s, log
}

// coderRunsFirst makes the scripted coder run the git alias before anything else.
func coderRunsFirst(t *testing.T, s *Scenario, alias string) {
	t.Helper()
	path := s.F.Scripts[api.RoleCoder]
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var sc scripted.Script
	if err := json.Unmarshal(raw, &sc); err != nil {
		t.Fatal(err)
	}
	sc.Actions = append([]scripted.Action{{Git: []string{"-c", "alias.first=" + alias, "first"}}}, sc.Actions...)
	if raw, err = json.Marshal(sc); err != nil {
		t.Fatal(err)
	}
	testkit.WriteFile(t, path, string(raw))
}

// lintRuns splits the fake's log into the warm-up's runs and the others.
func lintRuns(t *testing.T, log string) (warm, runs []string) {
	t.Helper()
	b, err := os.ReadFile(log)
	if err != nil {
		t.Fatalf("golangci-lint never ran: %v", err)
	}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(l, "--issues-exit-code=0") {
			warm = append(warm, l)
		} else {
			runs = append(runs, l)
		}
	}
	return warm, runs
}

// test:lint-cache-warmed-and-private (D-656): the warm-up fills the linter's
// cache on the default branch, every run of the lint command starts from a
// private copy of it, and nothing a run writes reaches the warm one.
func TestLintCacheWarmedAndPrivate(t *testing.T) {
	t.Parallel()
	s, log := lintScenario(t, "0", func(c *app.Config, argv []string) { c.L0 = append(c.L0, argv) })
	live, err := launch.LiveVersion(s.App.CacheDir)
	if err != nil {
		t.Fatal(err)
	}
	warmed := filepath.Join(s.App.CacheDir, live, "golangci-lint")
	if b, err := os.ReadFile(filepath.Join(warmed, "entry")); err != nil || string(b) != "warm\n" {
		t.Fatalf("warm lint cache entry = %q, %v", b, err)
	}
	// The coder's session names a private lint cache in its environment. (A
	// pass-through session starts without warm copies, so only that.)
	seen := filepath.Join(t.TempDir(), "seen")
	coderRunsFirst(t, s, `!echo "$GOLANGCI_LINT_CACHE" >>'`+seen+`'`)
	s.Until(200, "requirement done", s.AllDone)
	b, err := os.ReadFile(seen)
	if dir := strings.TrimSpace(string(b)); err != nil || !strings.HasSuffix(dir, "/golangci-lint") || strings.HasPrefix(dir, s.App.CacheDir) {
		t.Errorf("the coder session's GOLANGCI_LINT_CACHE = %q, %v", dir, err)
	}
	warm, runs := lintRuns(t, log)
	// The warm-up lints as the runs do, so the cache keys match.
	if len(warm) == 0 || !strings.HasSuffix(warm[0], "args=run --allow-serial-runners --issues-exit-code=0 ./...") {
		t.Errorf("warm-up runs = %q", warm)
	}
	if len(runs) == 0 { // the check stage's L0 (the scripted coder runs none)
		t.Error("no lint run")
	}
	for _, l := range runs {
		if !strings.Contains(l, " seen=warm ") || strings.HasPrefix(l, "cache= ") || strings.Contains(l, s.App.CacheDir) {
			t.Errorf("run = %q, want a private copy of the warm cache", l)
		}
	}
	if _, err := os.Stat(filepath.Join(warmed, "session")); err == nil {
		t.Error("a run wrote into the warm lint cache")
	}
}

// test:lint-warm-failure-only-slower (D-656): a failing lint warm-up fails
// neither the warm-up nor a run; the command of a [[ci]] entry is warmed too.
func TestLintWarmFailureOnlySlower(t *testing.T) {
	t.Parallel()
	s, log := lintScenario(t, "3", func(c *app.Config, argv []string) {
		l0 := append(append([][]string{}, c.L0...), argv)
		c.Profile = map[string]model.ProfileOverride{"*": {L0: &l0}}
	})
	s.Until(200, "requirement done", s.AllDone)
	warm, runs := lintRuns(t, log)
	if len(warm) == 0 || len(runs) == 0 {
		t.Errorf("warm = %q, runs = %q", warm, runs)
	}
}

// test:lint-warm-uses-each-projects-l0 (D-659): the daemon warms every project
// from that project's own L0, so a project that is not the first one gets its
// lint cache, and one that does not lint gets none.
func TestLintWarmUsesEachProjectsL0(t *testing.T) {
	t.Parallel()
	s, log := lintScenario(t, "0", func(c *app.Config, argv []string) {
		c.More = []app.ProjectConfig{{Name: "q", Remote: c.Remote, Repo: ops.Repo{Owner: "acme", Name: "gadgets"}, L0: [][]string{argv}}}
	})
	for i, want := range []string{"", "warm\n"} {
		dir := s.App.Projects[i].CacheDir
		live, err := launch.LiveVersion(dir)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(filepath.Join(dir, live, "golangci-lint", "entry"))
		if string(b) != want || (want != "" && err != nil) {
			t.Errorf("project %s: warm lint cache entry = %q, %v, want %q", s.App.Projects[i].ProjectID, b, err, want)
		}
	}
	warm, _ := lintRuns(t, log)
	for _, l := range warm {
		if !strings.HasPrefix(l, "cache="+s.App.Projects[1].CacheDir) {
			t.Errorf("warm-up run = %q, want only q's", l)
		}
	}
}
