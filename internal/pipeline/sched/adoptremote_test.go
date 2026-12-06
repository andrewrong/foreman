package sched

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// adoptWorkspace records, in one log, the adopts and the session launches, so a
// test can tell which came first.
type adoptWorkspace struct {
	recWorkspace
	log *[]string
	err error
}

func (w *adoptWorkspace) AdoptRemote(_ context.Context, reqID, repo, branch string) error {
	*w.log = append(*w.log, "adopt "+reqID+" "+repo+" "+branch)
	return w.err
}

type logStage struct {
	countingStage
	log *[]string
}

func (c *logStage) Start(ctx context.Context, j SessionJob, f func() error) (Proc, error) {
	*c.log = append(*c.log, "start "+j.SessionRepo)
	return c.countingStage.Start(ctx, j, f)
}

// codeRoundEnv is a requirement with a step in the code stage; pr > 0 gives it a
// pull request row (its branch is on GitHub).
func codeRoundEnv(t *testing.T, pr int, adoptErr error) (*Scheduler, *[]string) {
	t.Helper()
	var log []string
	tp := newTestProject()
	p := tp.project("p")
	p.Workspace = &adoptWorkspace{log: &log, err: adoptErr}
	p.Code = &logStage{log: &log}
	p.Slots = Slots{REST: "github/rest", Write: "github/content-create", Merge: "local/slots/merge/p"}
	s, _ := multiEnv(t, p)
	ctx := context.Background()
	req := model.Requirement{ID: "R-p-1", Kind: "feature", Source: "owner", Priority: "P2", SpecVersion: 1, Branch: "foreman/R-p-1", Size: "s", Status: "submitted"}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		t.Fatal(err)
	}
	st := model.Step{ID: "R-p-1/S1", ReqID: "R-p-1", Type: "build", Goal: "g", State: "running", Stage: "code"}
	if err := state.InsertStep(ctx, s.d.DB, s.d.Clock, st); err != nil {
		t.Fatal(err)
	}
	execSQL(t, s, `UPDATE requirements SET session_repo = '/sessions/R-p-1', session_repo_state = 'active' WHERE id = 'R-p-1'`)
	if pr > 0 {
		execSQL(t, s, `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-p-1', ?, 'foreman/R-p-1', 'abc', 'open')`, pr)
	}
	return s, &log
}

func runCodeRound(t *testing.T, s *Scheduler) {
	t.Helper()
	ctx := context.Background()
	st, err := s.loadStep(ctx, "R-p-1/S1")
	if err != nil {
		t.Fatal(err)
	}
	req, err := s.loadReq(ctx, "R-p-1")
	if err != nil {
		t.Fatal(err)
	}
	if out := s.runCode(ctx, st, req, runRow{ID: "run-1"}); out.Err != nil && !strings.Contains(out.Err.Error(), "adopt") {
		t.Logf("runCode: %v", out.Err)
	}
}

// test:coder-round-adopts-remote-branch (D-333): a coder round for a branch that
// is on GitHub starts from the remote tip (update-branch added a merge commit):
// the session repo is brought to it before the session launches.
func TestCoderRoundAdoptsRemoteBranch(t *testing.T) {
	s, log := codeRoundEnv(t, 7, nil)
	runCodeRound(t, s)
	got := strings.Join(*log, "\n")
	want := "adopt R-p-1 /sessions/R-p-1 foreman/R-p-1\nstart /sessions/R-p-1"
	if got != want {
		t.Errorf("order of events:\n%s\nwant:\n%s", got, want)
	}
}

// A branch that was never pushed has nothing to adopt: no network call is made.
func TestCoderRoundDoesNotAdoptAnUnpushedBranch(t *testing.T) {
	s, log := codeRoundEnv(t, 0, nil)
	runCodeRound(t, s)
	for _, e := range *log {
		if strings.HasPrefix(e, "adopt") {
			t.Fatalf("adopt for a branch without a pull request: %v", *log)
		}
	}
	if len(*log) == 0 {
		t.Fatal("the session did not start")
	}
}

// A failed adopt (no network, branch deleted) does not stop the round: the
// publish that follows decides.
func TestCoderRoundGoesOnWhenAdoptFails(t *testing.T) {
	s, log := codeRoundEnv(t, 7, errors.New("fetch failed"))
	runCodeRound(t, s)
	if len(*log) != 2 || !strings.HasPrefix((*log)[1], "start") {
		t.Fatalf("events %v, want an adopt and then the session start", *log)
	}
}

// The adopt is for the start of a round, not for every Tick that watches it.
func TestCoderRoundAdoptsOncePerRun(t *testing.T) {
	s, log := codeRoundEnv(t, 7, nil)
	runCodeRound(t, s)
	runCodeRound(t, s)
	n := 0
	for _, e := range *log {
		if strings.HasPrefix(e, "adopt") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d adopts in one Run: %v", n, *log)
	}
}
