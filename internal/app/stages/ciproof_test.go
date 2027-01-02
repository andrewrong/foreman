package stages

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/suite"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// D-732: the recorded proof must hold in the workflows of the default branch
// and of the head; once it does not, the requirement is not left to CI again.
func TestCiProofHoldsAtHead(t *testing.T) {
	t.Parallel()
	const wf = ".github/workflows/ci.yml"
	proving := "on: pull_request\njobs:\n  unit:\n    runs-on: x\n    steps:\n      - run: go test ./" + "...\n"
	weak := "on: pull_request\njobs:\n  unit:\n    runs-on: x\n    steps:\n      - run: go vet ./" + "...\n"
	for name, branch := range map[string]string{"head kept": "", "head lost": weak} {
		e := newSyncEnv(t)
		if err := os.MkdirAll(filepath.Join(e.work, ".github", "workflows"), 0o700); err != nil {
			t.Fatal(err)
		}
		e.commit("main", wf, proving)
		e.commit(syncBranch, "a.go", "package a\n")
		e.git(e.work, "merge", "origin/main", "-m", "sync")
		e.git(e.work, "push", "origin", "HEAD:refs/heads/"+syncBranch)
		e.git(e.work, "fetch", "origin")
		head := e.sync()
		s := e.suites()
		claim := suite.Claim{Req: "r1", Dir: ".", Argv: []string{"go", "test", "./..."}, Base: "base", Head: head}
		jobs, why, err := s.Cover(e.ctx, claim)
		if err != nil || !slices.Equal(jobs, []string{"unit"}) {
			t.Fatalf("%s: cover: %v %q %v", name, jobs, why, err)
		}
		if branch != "" {
			e.commit(syncBranch, wf, branch)
			head = e.sync()
		}
		reason, err := s.Holds(e.ctx, "r1", head)
		if err != nil || (reason != "") != (branch != "") {
			t.Errorf("%s: holds: %q %v", name, reason, err)
		}
		have, err := s.Jobs(e.ctx, "r1", nil)
		if branch == "" && (err != nil || !slices.Equal(have, []string{"unit"})) {
			t.Errorf("%s: jobs required: %v %v", name, have, err)
		}
		if branch == "" {
			continue
		}
		if again, _ := s.Holds(e.ctx, "r1", head); again == "" {
			t.Errorf("%s: forgotten before the check reran", name)
		}
		if err := s.Rechecking(e.ctx, "foreman/r1"); err != nil {
			t.Fatal(err)
		}
		jobs, why, err = s.Cover(e.ctx, claim)
		have, _ = s.Jobs(e.ctx, "r1", nil)
		again, _ := s.Holds(e.ctx, "r1", head)
		if err != nil || len(jobs) != 0 || why == "" || len(have) != 0 || again != "" {
			t.Errorf("%s: after the recheck: jobs %v, why %q, required %v, holds %q, %v", name, jobs, why, have, again, err)
		}
	}
}

// D-732: a requirement that edits the workflows is not proven by them.
func TestCiProofNotByOwnWorkflows(t *testing.T) {
	t.Parallel()
	const wf = ".github/workflows/ci.yml"
	proving := "on: pull_request\njobs:\n  unit:\n    runs-on: x\n    steps:\n      - run: go test ./" + "...\n"
	for file, proven := range map[string]bool{"a.go": true, wf: false} {
		e := newSyncEnv(t)
		head := e.branched(map[string]string{wf: proving}, map[string]string{file: proving + "# edited\n"})
		claim := suite.Claim{Req: "r1", Dir: ".", Argv: []string{"go", "test", "./..."}, Base: "base", Head: head}
		jobs, why, err := e.suites().Cover(e.ctx, claim)
		if err != nil || (len(jobs) > 0) != proven || (why == "") != proven {
			t.Errorf("changed %s: jobs %v, why %q, %v", file, jobs, why, err)
		}
	}
}

// D-732: a [[ci]] row declaring a CI step equivalent to the suite command proves
// it for the script content it pins: not for a change to that script, nor once
// the default branch has another content, and then the reason prints the hash.
func TestCiProofByDeclaredStepSuites(t *testing.T) {
	t.Parallel()
	argv := []string{"sh", "-c", "exec npx tsx --test $(ls tests/*.test.ts)"}
	files := map[string]string{"package.json": `{"scripts":{"test":"node scripts/run-tests.mjs"}}` + "\n",
		"scripts/run-tests.mjs":    "// every test\n",
		"tests/x.test.ts":          "// x\n",
		".github/workflows/ci.yml": "on: pull_request\njobs:\n  ci:\n    runs-on: x\n    steps:\n      - name: Tests\n        run: npm test\n"}
	row := schema.CICheck{Name: "Tests", Workflow: "ci.yml", Job: "ci", Step: "Tests", SameAs: argv,
		ScriptHash: "e1c9e54fb497e731e809f30841bd79184b732ed9f0591174ac75ea7422d3b04c"}
	fewer := map[string]string{"scripts/run-tests.mjs": "// fewer tests\n"}
	for name, c := range map[string]struct {
		main, branch map[string]string
		proven       bool
	}{"source changed": {branch: map[string]string{"a.js": "1\n"}, proven: true},
		"script changed":  {branch: fewer},
		"default changed": {main: fewer, branch: map[string]string{"a.js": "1\n"}}} {
		main := maps.Clone(files)
		maps.Copy(main, c.main)
		e := newSyncEnv(t)
		head := e.branched(main, c.branch)
		s := e.suites()
		s.Rows = func() []schema.CICheck { return []schema.CICheck{row} }
		jobs, why, err := s.Cover(e.ctx, suite.Claim{Req: "r1", Dir: ".", Argv: argv, Base: "base", Head: head})
		if err != nil || slices.Equal(jobs, []string{"ci"}) != c.proven || strings.Contains(why, "script_hash = ") == c.proven {
			t.Errorf("%s: jobs %v, why %q, %v", name, jobs, why, err)
		}
	}
}

// branched commits main's files, then the requirement branch's on top of them,
// and returns the branch head as the integration directory has it.
func (e *syncEnv) branched(main, branch map[string]string) string {
	e.t.Helper()
	put := func(ref string, files map[string]string) {
		for _, f := range slices.Sorted(maps.Keys(files)) {
			if err := os.MkdirAll(filepath.Join(e.work, filepath.Dir(f)), 0o700); err != nil {
				e.t.Fatal(err)
			}
			e.commit(ref, f, files[f])
		}
	}
	put("main", main)
	put(syncBranch, map[string]string{"b.go": "package a\n"})
	e.git(e.work, "merge", "origin/main", "-m", "sync")
	e.git(e.work, "push", "origin", "HEAD:refs/heads/"+syncBranch)
	put(syncBranch, branch)
	return e.sync()
}

// sync brings the pushed requirement branch into the integration directory.
func (e *syncEnv) sync() string {
	e.t.Helper()
	if err := e.w.Mirror.Update(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	if err := e.w.Integ.SyncFromMirror(e.ctx); err != nil {
		e.t.Fatal(err)
	}
	head, err := e.w.Mirror.BranchSHA(e.ctx, syncBranch)
	if err != nil {
		e.t.Fatal(err)
	}
	return head
}

func (e *syncEnv) suites() *SuiteRuns {
	e.t.Helper()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	home := e.t.TempDir()
	st, err := sqlite.Open(e.ctx, filepath.Join(home, "db"), clk)
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { st.Close() })
	s := NewSuiteRuns(st.Global, home, "p", clk, nil)
	s.Mirror, s.Integ = e.w.Mirror, e.w.Integ
	return s
}
