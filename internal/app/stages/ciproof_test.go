package stages

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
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
