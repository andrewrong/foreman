package ship

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (r *rig) pass(n, attempt int) Run {
	return Run{ID: int64(100 + n), Name: "test", Event: "push", Status: "completed", Conclusion: "success", Number: n, Attempt: attempt, Created: r.clk.Now()}
}

func (r *rig) fail(n, attempt int) Run {
	return Run{ID: int64(100 + n), Name: "test", Event: "push", Status: "completed", Conclusion: "failure", Number: n, Attempt: attempt, Created: r.clk.Now()}
}

func (r *rig) pending(n int) Run {
	return Run{ID: int64(100 + n), Name: "test", Event: "push", Status: "in_progress", Number: n, Attempt: 1, Created: r.clk.Now()}
}

// shipOne prepares one task branch and returns its name.
func (r *rig) shipOne(t *testing.T) string {
	t.Helper()
	r.taskBranch(t, "task/s", "s.txt", "s\n")
	return "task/s"
}

// test:ship-success-flow (D-267): the full path pushes ci/dev and dev/v1 with
// the SHA CI tested, runs the slow gate alongside CI, deploys, verifies,
// cleans a clean task worktree/branch and keeps a dirty one.
func TestShipSuccessFlow(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	wt := filepath.Join(t.TempDir(), "wt")
	must(t, r.work, "worktree", "add", "-q", wt, "-b", "task/keep", "dev/v1")
	commit(t, Git{Dir: wt, Env: identity()}, "k.txt", "k\n")
	if err := os.WriteFile(filepath.Join(wt, "wip.txt"), []byte("wip"), 0o644); err != nil {
		t.Fatal(err)
	}
	r.ci.script = [][]Run{{r.pending(7)}, {r.pass(7, 1)}}
	r.gates.slowStarted = make(chan struct{})
	r.ci.onPoll = func(n int) {
		if n == 1 {
			<-r.gates.slowStarted // CI is being polled only while the slow gate runs
		}
	}
	r.dep.current = []Current{{SHA: "old", Healthy: true}, {Healthy: true}}
	r.dep.sha = func() string { return must(t, r.remote, "rev-parse", "dev/v1") }
	stop := drive(r.clk, 20*time.Second)
	defer stop()
	// The operator's settings must not add refs the gate did not scan (D-718).
	must(t, r.work, "config", "push.followTags", "true")
	must(t, r.work, "tag", "-a", "-m", "local note", "local", b)

	if code := r.run(t, b, "task/keep"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if refs := must(t, r.remote, "for-each-ref", "--format=%(refname)"); refs != "refs/heads/ci/dev\nrefs/heads/dev/v1" {
		t.Errorf("the remote has refs beyond the two intended ones:\n%s", refs)
	}
	tested := must(t, r.remote, "rev-parse", "ci/dev")
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != tested {
		t.Errorf("dev/v1 %s != tested ci/dev %s", got, tested)
	}
	if r.dep.deployed != 1 {
		t.Errorf("deployed %d times", r.dep.deployed)
	}
	rec := r.latest(t)
	if rec.Exit != 0 || rec.Pushed != tested || rec.Ended.IsZero() {
		t.Errorf("record = %+v", rec)
	}
	if _, err := r.work.Run(context.Background(), "rev-parse", "--verify", "--quiet", "refs/heads/task/s"); err == nil {
		t.Error("merged branch task/s should be deleted after a verified deploy")
	}
	if _, err := os.Stat(wt); err != nil {
		t.Errorf("dirty worktree must be kept: %v", err)
	}
	if _, err := r.work.Run(context.Background(), "rev-parse", "--verify", "--quiet", "refs/heads/task/keep"); err != nil {
		t.Error("branch of a dirty worktree must be kept")
	}
	if !strings.Contains(r.out.String(), "worktree kept (dirty)") {
		t.Errorf("dirty worktree not reported:\n%s", r.out)
	}
}

// test:ship-ci-run-selection (D-267): only a push-event run created since the
// push counts, and of those the highest run number; an older failed run and a
// pull-request run never decide the result.
func TestShipCiRunSelection(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	old := r.fail(5, 1)
	old.Created = r.clk.Now().Add(-3 * time.Hour)
	pr := r.fail(9, 1)
	pr.Event = "pull_request"
	r.ci.script = [][]Run{{old, pr, r.pending(7)}, {old, pr, r.pass(7, 1)}}
	r.NoDeploy = true
	stop := drive(r.clk, 20*time.Second)
	defer stop()
	if code := r.run(t, b); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if r.ci.polls != 2 {
		t.Errorf("polls = %d, want 2 (the stale and PR runs must not end the wait)", r.ci.polls)
	}
}

// test:ship-ci-rerun-once (D-267): a failed run is rerun once; the failed
// attempt that is still on the list is not trusted, only a higher run_attempt
// is; a pass after the rerun is recorded as flaky and warned.
func TestShipCiRerunOnce(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	r.ci.script = [][]Run{{r.fail(7, 1)}, {r.fail(7, 1)}, {r.pending(7)}, {r.pass(7, 2)}}
	r.NoDeploy = true
	stop := drive(r.clk, 20*time.Second)
	defer stop()
	if code := r.run(t, b); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if len(r.ci.reruns) != 1 || r.ci.reruns[0] != 107 {
		t.Errorf("reruns = %v, want exactly [107]", r.ci.reruns)
	}
	if r.ci.polls != 4 {
		t.Errorf("polls = %d, want 4 (stale failed attempt must be skipped)", r.ci.polls)
	}
	rec := r.latest(t)
	if len(rec.Flaky) != 1 || !strings.Contains(r.out.String(), "flaky") {
		t.Errorf("flaky not recorded/warned: %+v\n%s", rec, r.out)
	}
}

// test:ship-ci-fails-after-rerun (D-267): a second failure after the one rerun
// is exit 20, dev is restored and never pushed, and the failed job log is shown.
func TestShipCiFailsAfterRerun(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	base := must(t, r.work, "rev-parse", "HEAD")
	r.ci.script = [][]Run{{r.fail(7, 1)}, {r.fail(7, 2)}}
	r.ci.logs = []string{"--- FAIL: TestBoom"}
	stop := drive(r.clk, 20*time.Second)
	defer stop()
	if code := r.run(t, b); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	if len(r.ci.reruns) != 1 {
		t.Errorf("reruns = %v, want one", r.ci.reruns)
	}
	if !strings.Contains(r.out.String(), "TestBoom") {
		t.Errorf("failed job log not shown:\n%s", r.out)
	}
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != base {
		t.Errorf("dev/v1 moved to %s", got)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD not restored: %s", head)
	}
}

// test:ship-ci-timeout (D-267): the 25 minute limit covers polling and the
// rerun together; a run that never finishes is exit 20.
func TestShipCiTimeout(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	r.ci.script = [][]Run{{r.pending(7)}}
	stop := drive(r.clk, 20*time.Second)
	defer stop()
	start := r.clk.Now()
	if code := r.run(t, b); code != 20 {
		t.Fatalf("exit %d, want 20", code)
	}
	if waited := r.clk.Now().Sub(start); waited < 25*time.Minute || waited > 26*time.Minute {
		t.Errorf("waited %v, want about 25m", waited)
	}
}

// test:ship-drift-before-push (D-267): when someone else pushes dev/v1 while CI
// runs, the lease push refuses (exit 20) and their commit survives.
func TestShipDriftBeforePush(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	r.ci.script = [][]Run{{r.pass(7, 1)}}
	other := Git{Dir: filepath.Join(t.TempDir(), "other"), Env: identity()}
	must(t, Git{Dir: filepath.Dir(other.Dir), Env: identity()}, "clone", "-b", "dev/v1", r.remote.Dir, other.Dir)
	commit(t, other, "theirs.txt", "t\n")
	theirs := must(t, other, "rev-parse", "HEAD")
	r.ci.onPoll = func(int) { must(t, other, "push", "origin", "dev/v1") }
	if code := r.run(t, b); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != theirs {
		t.Errorf("remote dev/v1 = %s, want their commit %s", got, theirs)
	}
}

// test:ship-slow-gate-failure (D-267): green CI with a failed slow gate is exit
// 11 and nothing reaches dev/v1; a failed CI with a failed slow gate is 20.
func TestShipSlowGateFailure(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	base := must(t, r.work, "rev-parse", "HEAD")
	r.ci.script = [][]Run{{r.pass(7, 1)}}
	r.gates.slowErr = errString("advisor BLOCK")
	if code := r.run(t, b); code != 11 {
		t.Fatalf("exit %d, want 11:\n%s", code, r.out)
	}
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != base {
		t.Errorf("dev/v1 moved: %s", got)
	}
}

// test:ship-deploy-not-verified (D-267): a deploy whose live version never
// matches within verify_timeout is exit 30 and dev/v1 stays pushed.
func TestShipDeployNotVerified(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	r.ci.script = [][]Run{{r.pass(7, 1)}}
	r.dep.current = []Current{{SHA: "old", Healthy: true}}
	stop := drive(r.clk, 5*time.Second)
	defer stop()
	start := r.clk.Now()
	if code := r.run(t, b); code != 30 {
		t.Fatalf("exit %d, want 30:\n%s", code, r.out)
	}
	if got := r.clk.Now().Sub(start); got < 2*time.Hour {
		t.Errorf("gave up after %v, want at least verify_timeout", got)
	}
	if got := must(t, r.remote, "rev-parse", "dev/v1"); got != must(t, r.remote, "rev-parse", "ci/dev") {
		t.Error("dev/v1 should stay pushed after a failed verify")
	}
}

// test:ship-signal-exit (D-267): a signal before the dev/v1 push is exit 130
// with BASE restored; after the push it is exit 32 and nothing is rolled back.
func TestShipSignalExit(t *testing.T) {
	r := newRig(t)
	b := r.shipOne(t)
	base := must(t, r.work, "rev-parse", "HEAD")
	ctx, cancel := context.WithCancel(context.Background())
	r.ci.script = [][]Run{{r.pending(7)}}
	r.ci.onPoll = func(int) { cancel() }
	r.Branches = []string{b}
	if code := r.Ship.Run(ctx); code != 130 {
		t.Fatalf("before push: exit %d, want 130", code)
	}
	if head := must(t, r.work, "rev-parse", "HEAD"); head != base {
		t.Errorf("HEAD %s, want restored BASE", head)
	}

	r2 := newRig(t)
	b2 := r2.shipOne(t)
	ctx2, cancel2 := context.WithCancel(context.Background())
	r2.ci.script = [][]Run{{r2.pass(7, 1)}}
	r2.dep.current = []Current{{SHA: "old", Healthy: true}}
	r2.dep.onDeploy = cancel2
	r2.Branches = []string{b2}
	if code := r2.Ship.Run(ctx2); code != 32 {
		t.Fatalf("after push: exit %d, want 32:\n%s", code, r2.out)
	}
	if got := must(t, r2.remote, "rev-parse", "dev/v1"); got != must(t, r2.remote, "rev-parse", "ci/dev") {
		t.Error("pushed dev/v1 must stay")
	}
}

// test:ship-only-deploy (D-267): --only-deploy deploys what dev/v1 already is,
// without merging, gating or pushing.
func TestShipOnlyDeploy(t *testing.T) {
	r := newRig(t)
	head := must(t, r.work, "rev-parse", "HEAD")
	r.OnlyDeploy = true
	r.dep.current = []Current{{SHA: head, Healthy: true}}
	r.dep.sha = func() string { return head }
	if code := r.run(t); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if r.dep.deployed != 1 || r.gates.fast != 0 {
		t.Errorf("deployed=%d fast=%d", r.dep.deployed, r.gates.fast)
	}
}
