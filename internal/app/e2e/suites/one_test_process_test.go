package suites

import (
	"context"
	"database/sql"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// suiteProject is a project of one language: its files, the suite command its
// config names, the change its coder makes and what runs in the session.
type suiteProject struct {
	lang    string
	files   map[string]string
	suite   []string
	change  map[string]string
	fix     map[string]string
	related []string         // tool invocations a session may make for the change
	rows    []schema.CICheck // the project's [[ci]] rows
	// until, if set, replaces the run to the end: the coder changes twice.
	until func(t *testing.T, s *Scenario, tools func() []string)
}

func suiteProjects() []suiteProject {
	return []suiteProject{
		{lang: "go", files: map[string]string{"go.mod": GoMod, "a/a.go": "package a\n"}, suite: []string{"go", "test", "./..."},
			change: map[string]string{"a/a.go": "package a\n\nvar A = 1\n"}, fix: map[string]string{"a/a.go": "package a\n\nvar A = 2\n"},
			related: []string{"go test ./a"}},
		{lang: "typescript", files: map[string]string{"package.json": "{}\n", "package-lock.json": "{}\n", "tsconfig.json": "{}\n", "src/x.ts": "export const x = 0\n",
			"tests/x.test.ts": "// x\n", "tests/y.test.ts": "// y\n"},
			suite:  []string{"sh", "-c", "exec npx tsx --test $(ls tests/*.test.ts | grep -v -e /deploy.test.ts)"},
			change: map[string]string{"tests/x.test.ts": "// x1\n"}, fix: map[string]string{"tests/x.test.ts": "// x2\n"},
			related: []string{"npx tsx --test --test-concurrency=N tests/x.test.ts"}},
		{lang: "python", files: map[string]string{"pyproject.toml": "[project]\nname = \"p\"\nversion = \"0\"\ndependencies = [\"pytest\"]\n", "uv.lock": "", "m.py": "", "tests/test_x.py": "", "tests/test_y.py": ""},
			suite:  []string{"uv", "run", "--frozen", "pytest"},
			change: map[string]string{"tests/test_x.py": "# 1\n"}, fix: map[string]string{"tests/test_x.py": "# 2\n"},
			related: []string{"uv run --frozen pytest tests/test_x.py"}},
		{lang: "rust", files: map[string]string{"Cargo.toml": "[package]\nname = \"core\"\nversion = \"0.1.0\"\n", "src/lib.rs": "", "Cargo.lock": ""},
			suite:  []string{"cargo", "test", "--workspace", "--locked"},
			change: map[string]string{"src/lib.rs": "// 1\n"}, fix: map[string]string{"src/lib.rs": "// 2\n"},
			related: []string{"cargo test --locked -p core"}},
	}
}

// capped is what every tool's environment must carry: the run's CPU share in
// each language's own variable (D-735). It notes a check, health or session run without it; the cache
// warm-up (under cache/) has its own environment and runs no test.
const capped = `case $PWD in */cache/*) ;; *) s=${FOREMAN_CPU_SHARE:-none}; v="$GOMAXPROCS $CARGO_BUILD_JOBS $RUST_TEST_THREADS $PYTEST_XDIST_AUTO_NUM_WORKERS"
case "$v" in "$s $s $s $s") ;; *) printf '%s|%s|%s\n' "$PWD" "$v" "$NODE_OPTIONS" >>"$0.uncapped";; esac;; esac
`

// toolRuns records every tool the daemon and the sessions start: "<directory>|<tool> <args>".
func toolRuns(t *testing.T, dir string) (bin string, runs func() []string) {
	t.Helper()
	bin = filepath.Join(dir, "shims")
	log := filepath.Join(dir, "tools.log")
	if err := os.MkdirAll(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"go", "npx", "npm", "uv", "cargo", "golangci-lint", "mise"} {
		body := "#!/bin/sh\n" + capped + "printf '%s|%s %s\\n' \"$PWD\" " + name + " \"$*\" >>'" + log + "'\n"
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return bin, func() []string {
		raw, _ := os.ReadFile(log)
		bare, _ := filepath.Glob(bin + "/*.uncapped")
		for _, f := range bare {
			b, _ := os.ReadFile(f)
			t.Errorf("%s ran without the CPU share (D-735):\n%s", filepath.Base(f), b)
		}
		// The share of the session (D-730) depends on the machine.
		raw = regexp.MustCompile(`--test-concurrency=[1-9]\d*`).ReplaceAll(raw, []byte("--test-concurrency=N"))
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

// counts splits the runs of the suite command into those of coder sessions, of
// the check stage and of the health gate (health are the runs its ticks made).
func counts(runs, healthRuns, suite []string) (session, check, health int) {
	want := strings.Join(suite, " ")
	if suite[0] == "sh" { // the shim sees what the shell expanded
		want = "npx tsx --test --test-concurrency=N tests/x.test.ts tests/y.test.ts" // D-735
	}
	for _, r := range runs {
		dir, cmd, _ := strings.Cut(r, "|")
		switch {
		case cmd != want:
		case strings.Contains(dir, "/sessions/"):
			session++
		case slices.Contains(healthRuns, r):
			health++
		default:
			check++
		}
	}
	return session, check, health
}

// l0Commit is a coder that commits files and then runs $FOREMAN_L0_CHECK.
func l0Commit(msg string, files map[string]string) scripted.Script {
	acts := TestFirst(msg, files)
	return scripted.Script{Actions: append(acts,
		scripted.Action{Git: []string{"-c", `alias.l0=!sh "$FOREMAN_L0_CHECK" >&2`, "l0"}},
		scripted.Action{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: CoderOkResult}},
		scripted.Action{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}})}
}

// runSuiteProject takes one requirement of p from seeded to merged and health
// checked, with a review fix round when asked, and returns the stages passed and
// the tool runs.
func runSuiteProject(t *testing.T, p suiteProject, withFix bool) (rows, runs, healthRuns []string, healths []string) {
	t.Helper()
	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	var tools func() []string
	s := NewScenarioTuned(t, seedSuiteReq, func(cfg *app.Config) {
		var bin string
		bin, tools = toolRuns(t, filepath.Dir(cfg.Home))
		cfg.Path = bin + ":" + cfg.Path
		cfg.Profiles = profiles
		// The suite stands in every place a project can name it: [profile.*], a
		// [[ci]] l0 row and the top-level l0.
		cfg.L0MaxProcs = 2 // the CPU share sessions get (D-730)
		cfg.Profile = map[string]model.ProfileOverride{p.lang: {L0: &[][]string{p.suite}, Full: &[][]string{p.suite}},
			model.ProjectWide: {L0: &[][]string{p.suite, {"sh", "-c", "GOMAXPROCS=64 go vet ./."}}}}
		// An explicit higher parallelism is lowered in every stage (D-735): the
		// shims note a GOMAXPROCS other than the share.
		cfg.L0 = [][]string{p.suite}
		cfg.Logf = t.Logf
		if p.rows != nil {
			cfg.CILive = func(string) schema.Project { return schema.Project{L0: [][]string{p.suite}, CI: p.rows} }
		}
	})
	files := maps.Clone(p.files)
	files["mise.toml"] = "[tools]\ngo = \"1\"\nnode = \"24\"\nuv = \"1\"\nrust = \"1\"\n"
	s.F.PushMain(files, "project")
	SeedWarmCache(t, s.F.Home, "p", s.F.RemoteSHA("refs/heads/main"))
	// The project is admitted: its tools declared, its rehearsal passed. A new
	// daemon process reads both.
	restart := func(write string) {
		t.Helper()
		if err := s.App.Stores.Global.Write(t.Context(), func(tx *sql.Tx) error {
			_, err := tx.Exec(write)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.App.Close(); err != nil {
			t.Fatal(err)
		}
		if s.App, err = app.Compose(t.Context(), s.Cfg); err != nil {
			t.Fatal(err)
		}
	}
	restart(`INSERT INTO onboarding_rehearsal (project, passed, at, detail) VALUES ('p', 1, '2027-01-15T00:00:00Z', '')`)
	t.Cleanup(func() { s.App.Close() })
	s.Q.Push(api.RoleCoder, l0Commit("change", p.change))
	if withFix {
		s.Q.Push(api.RoleCoder, l0Commit("fix", p.fix))
		s.Q.Push(api.RoleReviewer, ReviewerSays("changes", slices.Collect(maps.Keys(p.fix))[0], 1, "do it again"))
	}
	s.Q.Push(api.RoleReviewer, ReviewerSays("approve", "", 0))
	t.Cleanup(func() {
		var bp string
		Query(t, s.App, `SELECT COALESCE(bp, '') FROM requirements`, &bp)
		if t.Failed() {
			t.Log(bp, tools())
		}
	})
	health := func() {
		t.Helper()
		n := len(tools())
		var out strings.Builder
		if !s.App.HealthTick(t.Context(), &out) {
			t.Fatalf("%s: no health check was due", p.lang)
		}
		t.Log(out.String())
		healthRuns = append(healthRuns, tools()[n:]...)
		var rec string
		if err := s.App.Stores.Global.Read(t.Context(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT value FROM meta WHERE key = 'health/p'`).Scan(&rec)
		}); err != nil {
			t.Fatal(err)
		}
		healths = append(healths, rec+strings.Join(s.App.HealthLines(), "\n"))
	}
	if p.until != nil {
		s.Q.Push(api.RoleCoder, l0Commit("fix", p.fix))
		p.until(t, s, tools)
		return nil, tools(), nil, nil
	}
	s.Tick()
	health() // the head before the change
	s.Until(60, p.lang+" done", s.AllDone)
	s.Tick()
	// A new foreman release checks the health again (D-411), now of the merged
	// head, whose tree the check stage passed.
	restart(`UPDATE meta SET value = json_set(value, '$.version', 'older') WHERE key = 'health/p'`)
	s.Tick() // the mirror sees the merge
	health()
	return s.Rows, tools(), healthRuns, healths
}

func seedSuiteReq(t *testing.T, a *app.App, clk clock.Clock) {
	t.Helper()
	req := model.Requirement{ID: ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, Flow: model.FlowBlueprint,
		SpecVersion: 1, Branch: "foreman/" + ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "a change", Goal: "change the project", Change: []string{"src"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "When it runs the system shall behave", Verify: model.VerifyReading, VerifyDetail: "read the diff", SandboxOK: true}}}}
	if err := state.InsertRequirement(context.Background(), a.Stores.Work, req); err != nil {
		t.Fatal(err)
	}
}

// fourLanguages runs one scenario per language, side by side, and requires the
// same stages of all of them.
func fourLanguages(t *testing.T, run func(t *testing.T, p suiteProject) (stages []string)) {
	t.Helper()
	projects := suiteProjects()
	stages := make([][]string, len(projects))
	t.Cleanup(func() { // after the parallel subtests
		for i, got := range stages {
			if !slices.Equal(got, stages[0]) {
				t.Errorf("%s stages differ from go:\n%v\n%v", projects[i].lang, got, stages[0])
			}
		}
	})
	for i, p := range projects {
		t.Run(p.lang, func(t *testing.T) {
			t.Parallel()
			stages[i] = run(t, p)
		})
	}
}

// D-731: every language goes through the same stages, a review fix round
// included; the session never runs the whole suite, the check stage runs it
// once per new tree, and no tree that passed runs it again.
func TestOneTestProcessFourLanguages(t *testing.T) {
	t.Parallel()
	fourLanguages(t, func(t *testing.T, p suiteProject) []string {
		rows, runs, healthRuns, _ := runSuiteProject(t, p, true)
		session, check, health := counts(runs, healthRuns, p.suite)
		// health 1: the base head before the change; the merged head has the
		// tree the check stage already passed.
		if session != 0 || check != 2 || health != 1 {
			t.Errorf("full runs: session %d (want 0), check %d (want 2), health %d (want 1)\n%s",
				session, check, health, strings.Join(runs, "\n"))
		}
		for _, want := range p.related {
			if !slices.ContainsFunc(runs, func(r string) bool { return strings.Contains(r, "/sessions/") && strings.HasSuffix(r, "|"+want) }) {
				t.Errorf("the session did not run %q\n%s", want, strings.Join(runs, "\n"))
			}
		}
		return rows
	})
}

// ciFor is a pull request workflow whose job "ci" runs p's suite.
func ciFor(p suiteProject, job string) string {
	cmd := strings.Join(p.suite, " ")
	if p.suite[0] == "sh" {
		cmd = p.suite[2]
	}
	// The fake remote is a Go module too: its suite is proven by the same job.
	if p.lang != "go" {
		cmd += "\n          go test ./..."
	}
	return "name: CI\non: pull_request\njobs:\n  " + job + ":\n    runs-on: x\n    steps:\n      - run: |\n          " + cmd + "\n"
}

// D-732: with a CI job proven to run the suite, no stage runs it on this
// machine in any language; check runs the related tests, and the health check
// without CI's verdict is not recorded as a pass of the whole suite. TypeScript
// is proven by a declared [[ci]] row of the live config, the others by the
// workflow's own command.
func TestCiProofLeavesSuitesToCi(t *testing.T) {
	t.Parallel()
	fourLanguages(t, func(t *testing.T, p suiteProject) []string {
		if p.lang == "typescript" {
			p = declaredSuite()
		} else {
			p.files[".github/workflows/ci.yml"] = ciFor(p, "ci")
		}
		rows, runs, healthRuns, healths := runSuiteProject(t, p, false)
		session, check, health := counts(runs, healthRuns, p.suite)
		if session != 0 || check != 0 || health != 0 {
			t.Errorf("full runs: session %d, check %d, health %d, want none\n%s", session, check, health, strings.Join(runs, "\n"))
		}
		for _, want := range p.related {
			if !slices.ContainsFunc(runs, func(r string) bool { return !strings.Contains(r, "/sessions/") && strings.HasSuffix(r, "|"+want) }) {
				t.Errorf("check did not run %q\n%s", want, strings.Join(runs, "\n"))
			}
		}
		if !strings.Contains(healths[0], `"reduced":true`) || strings.Contains(healths[0], "unproven") {
			t.Errorf("health before CI finished: %s", healths[0])
		}
		return rows
	})
}

// D-732: the job a suite was left to must succeed on the head: checks that
// pass without it do not merge.
func TestCiProofJobRequiredForMerge(t *testing.T) {
	t.Parallel()
	p := suiteProjects()[0]
	p.files[".github/workflows/ci.yml"] = ciFor(p, "unit")
	p.until = func(t *testing.T, s *Scenario, _ func() []string) {
		var found string
		s.Until(40, "the missing job fails L1", func() bool {
			Query(t, s.App, `SELECT COALESCE(group_concat(log_tail), '') FROM findings WHERE kind = 'check'`, &found)
			return found != "" || len(s.Gh.Merges) > 0
		})
		if len(s.Gh.Merges) > 0 || !strings.Contains(found, "did not conclude success on this head: unit") {
			t.Errorf("merges %d, findings %s", len(s.Gh.Merges), found)
		}
	}
	runSuiteProject(t, p, false)
}

// D-732: the tests CI failed in are run by the fix round although the fix does
// not touch them.
func TestCiProofFailedTestsForced(t *testing.T) {
	t.Parallel()
	p := suiteProjects()[1]
	p.files["tests/z.test.ts"] = "// z\n"
	p.files[".github/workflows/ci.yml"] = ciFor(p, "ci")
	p.until = func(t *testing.T, s *Scenario, tools func() []string) {
		s.Gh.Plan = func(head string, _ int) CiOutcome {
			if head == s.Gh.Pr.Head.SHA && len(s.Gh.Heads) == 1 {
				return CiOutcome{Conclusion: "failure", Log: "test at tests/y.test.ts:3:1\n✖ adds numbers (2ms)\n"}
			}
			return CiOutcome{Conclusion: "success"}
		}
		want := "|npx tsx --test --test-concurrency=N tests/x.test.ts tests/y.test.ts"
		s.Until(40, "the fix round tests what failed", func() bool {
			return slices.ContainsFunc(tools(), func(r string) bool { return strings.Contains(r, "/sessions/") && strings.HasSuffix(r, want) })
		})
	}
	runSuiteProject(t, p, false)
}

// declaredSuite is the typescript project whose CI reaches its tests through a
// package script, with the [[ci]] row that declares the step equivalent.
func declaredSuite() suiteProject {
	p := suiteProjects()[1]
	p.files["package.json"] = `{"scripts":{"test":"node scripts/run-tests.mjs"}}` + "\n"
	p.files["scripts/run-tests.mjs"] = "// every test\n"
	p.files[".github/workflows/ci.yml"] = "name: CI\non: pull_request\njobs:\n  ci:\n    runs-on: x\n    steps:\n      - name: Tests\n        run: npm test\n      - run: go test ./" + "...\n"
	p.rows = []schema.CICheck{{Name: "Tests", Workflow: "ci.yml", Job: "ci", Step: "Tests", SameAs: p.suite, ScriptHash: "e1c9e54fb497e731e809f30841bd79184b732ed9f0591174ac75ea7422d3b04c"}, {Workflow: "ci.yml", Job: "ci", Step: "#2", Waive: "the fake remote seed"},
		{Workflow: "secrets.yml", Job: "scan", Waive: "runs only on GitHub"}}
	return p
}

// D-732: the proof is read again at merge: when the job kept its name and lost
// its tests, the requirement goes back to check, which runs the suite here, and
// merges without asking anyone.
func TestCiProofWithdrawnAtMerge(t *testing.T) {
	t.Parallel()
	p := suiteProjects()[0]
	p.files[".github/workflows/ci.yml"] = ciFor(p, "ci")
	p.until = func(t *testing.T, s *Scenario, tools func() []string) {
		var bp string
		state := func(want string) func() bool {
			return func() bool {
				Query(t, s.App, `SELECT COALESCE(bp, '') FROM requirements`, &bp)
				return strings.Contains(bp, want)
			}
		}
		s.Until(40, "the suite was left to CI", state("ci_wait"))
		if _, check, _ := counts(tools(), nil, p.suite); check != 0 || len(s.Gh.Merges) != 0 {
			t.Fatalf("before: %d full runs, %d merges", check, len(s.Gh.Merges))
		}
		s.F.PushMain(map[string]string{".github/workflows/ci.yml": strings.Replace(ciFor(p, "ci"), "go test", "go vet", 1)}, "drop the tests from CI")
		s.Q.Push(api.RoleReviewer, ReviewerSays("approve", "", 0))
		s.Until(60, "merged after a local run", s.AllDone)
		if _, check, _ := counts(tools(), nil, p.suite); check != 1 || len(s.Gh.Merges) != 1 {
			t.Errorf("full runs %d (want 1), merges %d (want 1)\n%s", check, len(s.Gh.Merges), strings.Join(tools(), "\n"))
		}
	}
	runSuiteProject(t, p, false)
}

// D-735: a node suite only npm test reaches cannot be capped; foreman status
// says so in one line.
func TestStatusSaysUncappedNodeScript(t *testing.T) {
	t.Parallel()
	p := suiteProjects()[1]
	p.suite = []string{"npm", "test"}
	p.files["package.json"] = `{"scripts":{"test":"node --test"}}` + "\n"
	_, _, _, healths := runSuiteProject(t, p, false)
	want := "项目 p：本机 node 测试没有限并行，因为命令经由脚本（npm test）"
	if strings.Count(healths[0], want) != 1 {
		t.Errorf("status lacks %q:\n%s", want, healths[0])
	}
}
