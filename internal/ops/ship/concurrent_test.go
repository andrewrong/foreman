package ship

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// sibling is a second ship of the same local repository: same clone, same
// remote, same clock and same lock file, but its own gates, CI and records.
func (r *rig) sibling(t *testing.T) *rig {
	t.Helper()
	s := &rig{work: r.work, remote: r.remote, clk: r.clk, gates: &fakeGates{}, spec: &fakeSpec{}, ci: &fakeCI{}, dep: &fakeDeployer{}, out: &bytes.Buffer{}}
	s.logDir = filepath.Join(t.TempDir(), "ship")
	s.ci.head = r.ci.head
	cfg := r.Config
	cfg.RecordDir = s.logDir
	s.Ship = &Ship{Config: cfg, Git: r.work, Clock: r.clk, CI: s.ci, Gates: s.gates, Spec: s.spec, Deploy: s.dep, Out: s.out}
	s.greenScript(t)
	return s
}

func (r *rig) isAncestor(t *testing.T, g Git, rev, of string) bool {
	t.Helper()
	_, err := g.Run(context.Background(), "merge-base", "--is-ancestor", rev, of)
	return err == nil
}

// test:ship-concurrent-ships-land-in-order (D-344): two and three ships of one
// local repository started at once serialize on the lock; every branch lands on
// origin dev, each ship based on the previous one's pushed commit, and the main
// worktree ends fast-forwarded to origin.
func TestShipConcurrentShipsLandInOrder(t *testing.T) {
	for _, n := range []int{2, 3} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			first := newRig(t)
			first.green(t)
			rigs := []*rig{first}
			for i := 1; i < n; i++ {
				rigs = append(rigs, first.sibling(t))
			}
			names := make([]string, n)
			for i := range names {
				names[i] = fmt.Sprintf("task/c%d", i)
				first.taskBranch(t, names[i], fmt.Sprintf("c%d.txt", i), "x\n")
			}
			codes := make([]int, n)
			var wg sync.WaitGroup
			for i, r := range rigs {
				wg.Add(1)
				go func() {
					defer wg.Done()
					r.Branches = []string{names[i]}
					r.NoDeploy = true
					codes[i] = r.Ship.Run(context.Background())
				}()
			}
			wg.Wait()
			first.assertLanded(t, rigs, codes, names)
		})
	}
}

// assertLanded checks that every ship of a concurrent group succeeded, its
// branch is on origin dev, each ship was based on a previous one's push, and
// the main worktree ended fast-forwarded and clean.
func (r *rig) assertLanded(t *testing.T, rigs []*rig, codes []int, names []string) {
	t.Helper()
	n := len(rigs)
	dev := must(t, r.remote, "rev-parse", "dev/v1")
	for i, g := range rigs {
		if codes[i] != 0 {
			t.Fatalf("ship %d exit %d:\n%s", i, codes[i], g.out)
		}
		if !r.hasFile(t, r.remote, dev, fmt.Sprintf("c%d.txt", i)) {
			t.Errorf("branch %s is not in origin dev/v1: a merge was lost", names[i])
		}
	}
	pushed := map[string]bool{dev: true}
	var bases []string
	for _, g := range rigs {
		rec := g.latest(t)
		bases = append(bases, rec.Base)
		pushed[rec.Pushed] = true
	}
	if len(pushed) != n {
		t.Errorf("pushed commits %v, want %d distinct", pushed, n)
	}
	linked := 0
	for _, b := range bases {
		if pushed[b] {
			linked++
		}
	}
	if linked != n-1 {
		t.Errorf("%d ships based on a previous push, want %d (bases %v)", linked, n-1, bases)
	}
	if got := must(t, r.work, "rev-parse", "dev/v1"); got != dev {
		t.Errorf("main worktree dev/v1 %s, want origin %s", got, dev)
	}
	if st := must(t, r.work, "status", "--porcelain"); st != "" {
		t.Errorf("main worktree dirty: %q", st)
	}
}

// test:ship-dry-run-concurrent-with-ship (D-344): a dry-run started while a real
// ship waits for CI takes no lock, merges only in its own worktree, and neither
// run disturbs the other or the main worktree's dev ref.
func TestShipDryRunConcurrentWithShip(t *testing.T) {
	real := newRig(t)
	real.NoDeploy = true
	real.taskBranch(t, "task/real", "real.txt", "r\n")
	real.taskBranch(t, "task/dry", "dry.txt", "d\n")
	dry := real.sibling(t)
	dry.DryRun = true
	base := must(t, real.work, "rev-parse", "dev/v1")

	inCI, release := make(chan struct{}), make(chan struct{})
	real.ci.script = [][]Run{{real.pass(7, 1)}}
	real.ci.onPoll = func(int) { close(inCI); <-release }
	t.Cleanup(drive(real.clk, 20*time.Second))
	var realCode int
	done := make(chan struct{})
	go func() {
		defer close(done)
		real.Branches = []string{"task/real"}
		realCode = real.Ship.Run(context.Background())
	}()
	<-inCI // the real ship holds the lock, its merge sits in its private worktree

	dry.Branches = []string{"task/dry"}
	if code := dry.Ship.Run(context.Background()); code != 0 {
		t.Fatalf("dry-run exit %d:\n%s", code, dry.out)
	}
	if got := must(t, real.work, "rev-parse", "dev/v1"); got != base {
		t.Errorf("main worktree dev/v1 moved to %s while ships ran", got)
	}
	if strings.Contains(dry.out.String(), "waiting") {
		t.Errorf("dry-run waited for the lock:\n%s", dry.out)
	}
	close(release)
	<-done
	if realCode != 0 {
		t.Fatalf("real ship exit %d:\n%s", realCode, real.out)
	}
	dev := must(t, real.remote, "rev-parse", "dev/v1")
	if !real.hasFile(t, real.remote, dev, "real.txt") || real.hasFile(t, real.remote, dev, "dry.txt") {
		t.Error("origin dev must hold the real branch only")
	}
	if got := must(t, real.work, "rev-parse", "dev/v1"); got != dev {
		t.Errorf("main dev/v1 %s, want fast-forward to origin %s", got, dev)
	}
}

// test:ship-private-worktree-shared-refs (D-344): merge, gates and push happen in
// a private detached worktree: while the gates run, the main worktree, its HEAD
// and dev ref are untouched, even when the main tree is dirty or dev/v1 is
// not at origin; the private worktree is gone afterwards on success, gate
// failure, merge conflict and interruption alike.
func TestShipPrivateWorktreeSharedRefs(t *testing.T) {
	check := checkPrivateTree
	t.Run("success with a dirty main tree", func(t *testing.T) {
		r := newRig(t)
		r.green(t)
		check(t, r, func(r *rig) {
			if err := os.WriteFile(filepath.Join(r.work.Dir, "a.txt"), []byte("wip"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, 0)
		if !strings.Contains(r.out.String(), "main worktree left as it is") {
			t.Errorf("skipped fast-forward not reported:\n%s", r.out)
		}
		if got := must(t, r.work, "status", "--porcelain"); got != "M a.txt" && got != " M a.txt" {
			t.Errorf("status = %q", got)
		}
	})
	t.Run("gate failure", func(t *testing.T) {
		r := newRig(t)
		r.gates.fastErr = errString("vet")
		check(t, r, nil, 11)
	})
	t.Run("merge conflict", func(t *testing.T) {
		r := newRig(t)
		check(t, r, func(r *rig) {
			commit(t, r.work, "p.txt", "dev\n") // add/add conflict with task/p
			must(t, r.work, "push", "origin", "dev/v1")
		}, 10)
	})
	t.Run("interrupted", func(t *testing.T) {
		r := newRig(t)
		r.taskBranch(t, "task/i", "i.txt", "i\n")
		ctx, cancel := context.WithCancel(context.Background())
		r.ci.script = [][]Run{{r.pending(7)}}
		r.ci.onPoll = func(int) { cancel() }
		r.Branches = []string{"task/i"}
		if code := r.Ship.Run(ctx); code != 130 {
			t.Fatalf("exit %d, want 130", code)
		}
		if wl := must(t, r.work, "worktree", "list", "--porcelain"); strings.Count(wl, "worktree ") != 1 {
			t.Errorf("worktrees left:\n%s", wl)
		}
		if _, err := os.Stat(r.gates.dir); !os.IsNotExist(err) {
			t.Errorf("private worktree left: %v", err)
		}
	})
}

// checkPrivateTree ships task/p (after mut) and asserts that while the gates
// run nothing shared moved and the gates sit in a private worktree, which is
// gone again afterwards.
func checkPrivateTree(t *testing.T, r *rig, mut func(r *rig), want int) {
	t.Helper()
	r.taskBranch(t, "task/p", "p.txt", "p\n")
	if mut != nil {
		mut(r)
	}
	r.NoDeploy = true
	before := r.snap(t)
	var inGate string
	r.gates.onFast = func() {
		inGate = r.gates.dir
		s := r.snap(t)
		if !strings.Contains(s.worktrees, r.gates.dir) {
			t.Errorf("private worktree %s not registered:\n%s", r.gates.dir, s.worktrees)
		}
		s.worktrees = before.worktrees // the private one is expected to differ
		if s != before {
			t.Errorf("shared state changed during the gates:\nbefore %+v\nin     %+v", before, s)
		}
		if r.gates.dir == "" || r.gates.dir == r.work.Dir {
			t.Errorf("gates run in %q, want a private worktree", r.gates.dir)
		}
	}
	if code := r.run(t, "task/p"); code != want {
		t.Fatalf("exit %d, want %d:\n%s", code, want, r.out)
	}
	if inGate != "" {
		if _, err := os.Stat(inGate); !os.IsNotExist(err) {
			t.Errorf("private worktree %s left behind (%v)", inGate, err)
		}
	}
	if wl := must(t, r.work, "worktree", "list", "--porcelain"); strings.Count(wl, "worktree ") != 1 {
		t.Errorf("worktrees left:\n%s", wl)
	}
}

// test:ship-bases-on-origin-after-lock (D-344): after taking the lock the ship
// fetches and bases the merge on origin dev, never on the local branch, and the
// main worktree's dev is only fast-forwarded afterwards.
func TestShipBasesOnOriginAfterLock(t *testing.T) {
	r := newRig(t)
	r.green(t)
	r.NoDeploy = true
	r.taskBranch(t, "task/o", "o.txt", "o\n")
	other := Git{Dir: filepath.Join(t.TempDir(), "other"), Env: identity()}
	must(t, Git{Dir: filepath.Dir(other.Dir), Env: identity()}, "clone", "-b", "dev/v1", r.remote.Dir, other.Dir)
	commit(t, other, "ahead.txt", "a\n")
	must(t, other, "push", "origin", "dev/v1")
	ahead := must(t, other, "rev-parse", "HEAD")
	if got := must(t, r.work, "rev-parse", "dev/v1"); got == ahead {
		t.Fatal("setup: local dev must be behind origin")
	}
	if code := r.run(t, "task/o"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	rec := r.latest(t)
	if rec.Base != ahead {
		t.Errorf("base %s, want origin dev %s", rec.Base, ahead)
	}
	dev := must(t, r.remote, "rev-parse", "dev/v1")
	if !r.hasFile(t, r.remote, dev, "ahead.txt") || !r.hasFile(t, r.remote, dev, "o.txt") {
		t.Error("origin dev lost a commit")
	}
	if got := must(t, r.work, "rev-parse", "dev/v1"); got != dev {
		t.Errorf("main dev/v1 %s, want fast-forward to %s", got, dev)
	}
	if st := must(t, r.work, "status", "--porcelain"); st != "" {
		t.Errorf("main worktree dirty after fast-forward: %q", st)
	}
}

// test:ship-local-dev-fast-forward-only (D-344): a local dev that has diverged
// from origin is never rewritten after a push.
func TestShipLocalDevFastForwardOnly(t *testing.T) {
	r := newRig(t)
	r.green(t)
	r.NoDeploy = true
	r.taskBranch(t, "task/f", "f.txt", "f\n")
	commit(t, r.work, "local-only.txt", "l\n") // unpushed local commit on dev
	mine := must(t, r.work, "rev-parse", "dev/v1")
	if code := r.run(t, "task/f"); code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
	if got := must(t, r.work, "rev-parse", "dev/v1"); got != mine {
		t.Errorf("diverged local dev/v1 rewritten to %s", got)
	}
	if !strings.Contains(r.out.String(), "main worktree left as it is") {
		t.Errorf("skip not reported:\n%s", r.out)
	}
	dev := must(t, r.remote, "rev-parse", "dev/v1")
	if r.hasFile(t, r.remote, dev, "local-only.txt") {
		t.Error("an unpushed local commit leaked into origin dev")
	}
}

// test:ship-lock-waiter-names-holder (D-344): a ship that finds the lock taken
// prints who holds it and for how long, waits on the clock, and proceeds once
// the holder lets go.
func TestShipLockWaiterNamesHolder(t *testing.T) {
	r := newRig(t)
	r.greenScript(t)
	r.NoDeploy = true
	r.taskBranch(t, "task/w", "w.txt", "w\n")
	hold, err := AcquireLock(context.Background(), r.LockPath, Holder{Session: "sess-A", PID: os.Getpid(), Started: r.clk.Now()}, r.clk, time.Second, func(string, ...any) {})
	if err != nil {
		t.Fatal(err)
	}
	r.Branches = []string{"task/w"}
	done := make(chan int)
	go func() { done <- r.Ship.Run(context.Background()) }()
	r.clk.BlockUntil(1) // the waiter is sleeping on the clock
	r.clk.Advance(90 * time.Second)
	r.clk.BlockUntil(1)
	out := r.out.String()
	for _, want := range []string{"waiting for the ship lock", "sess-A", fmt.Sprintf("pid %d", os.Getpid()), "1m30s"} {
		if !strings.Contains(out, want) {
			t.Errorf("waiter output lacks %q:\n%s", want, out)
		}
	}
	if r.gates.fast != 0 {
		t.Error("the waiter ran before the lock was free")
	}
	hold()
	t.Cleanup(drive(r.clk, time.Second))
	if code := <-done; code != 0 {
		t.Fatalf("exit %d:\n%s", code, r.out)
	}
}

// test:ship-lock-takes-over-dead-holder (D-344): a holder file naming a dead pid
// with nobody holding the lock is taken over as stale and reported.
func TestShipLockTakesOverDeadHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ship.lock")
	dead := exec.Command("true")
	if err := dead.Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path+".holder", []byte(fmt.Sprintf(`{"session":"gone","pid":%d,"started":"2026-12-03T09:00:00Z"}`, dead.Process.Pid)), 0o644); err != nil {
		t.Fatal(err)
	}
	var said []string
	clk := clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	release, err := AcquireLock(context.Background(), path, Holder{Session: "me", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second,
		func(f string, a ...any) { said = append(said, fmt.Sprintf(f, a...)) })
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if joined := strings.Join(said, "\n"); !strings.Contains(joined, "stale") || !strings.Contains(joined, "gone") {
		t.Errorf("takeover not reported: %q", joined)
	}
	b, _ := os.ReadFile(path + ".holder")
	if !strings.Contains(string(b), `"me"`) || !strings.Contains(string(b), fmt.Sprint(os.Getpid())) {
		t.Errorf("holder file not rewritten: %s", b)
	}
	release()
	if _, err := os.Stat(path + ".holder"); !os.IsNotExist(err) {
		t.Errorf("holder file survives a clean release: %v", err)
	}
}

// TestHelperHoldLock is the child process of TestShipLockReleasedWhenHolderKilled.
func TestHelperHoldLock(t *testing.T) {
	path := os.Getenv("SHIP_TEST_HOLD_LOCK")
	if path == "" {
		t.Skip("helper process only")
	}
	clk := clock.Real()
	if _, err := AcquireLock(context.Background(), path, Holder{Session: "victim", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second, func(string, ...any) {}); err != nil {
		fmt.Println("error", err)
		os.Exit(1)
	}
	fmt.Println("locked")
	select {} // until killed
}

// test:ship-lock-released-when-holder-killed (D-344): a holder that is killed
// without releasing (the kernel drops its flock) is replaced by the waiting ship.
func TestShipLockReleasedWhenHolderKilled(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ship.lock")
	child := exec.Command(os.Args[0], "-test.run=^TestHelperHoldLock$")
	child.Env = append(os.Environ(), "SHIP_TEST_HOLD_LOCK="+path)
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 7)
	if _, err := stdout.Read(buf); err != nil || string(buf) != "locked\n" {
		t.Fatalf("child did not lock: %q %v", buf, err)
	}
	clk := clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	var mu sync.Mutex
	var said []string
	got := make(chan error, 1)
	go func() {
		release, err := AcquireLock(context.Background(), path, Holder{Session: "me", PID: os.Getpid(), Started: clk.Now()}, clk, time.Second,
			func(f string, a ...any) { mu.Lock(); said = append(said, fmt.Sprintf(f, a...)); mu.Unlock() })
		if err == nil {
			release()
		}
		got <- err
	}()
	clk.BlockUntil(1) // waiting while the child is alive
	_ = child.Process.Kill()
	_ = child.Wait()
	t.Cleanup(drive(clk, time.Second))
	if err := <-got; err != nil {
		t.Fatalf("waiter: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(said) == 0 || !strings.Contains(said[0], "victim") {
		t.Errorf("waiter never named the holder: %q", said)
	}
}

// test:ship-pushes-tested-commit-fast-forward-only (D-344): dev gets exactly the
// commit CI tested, as a plain fast-forward push; a remote that moved is a
// clear non-fast-forward refusal and keeps the other commit.
func TestShipPushesTestedCommitFastForwardOnly(t *testing.T) {
	work, remote := fixture(t)
	base := must(t, work, "rev-parse", "HEAD")
	must(t, work, "checkout", "-b", "task/y")
	commit(t, work, "b.txt", "y\n")
	must(t, work, "checkout", "dev/v1")
	if err := work.Merge(context.Background(), "task/y", base); err != nil {
		t.Fatal(err)
	}
	tested := must(t, work, "rev-parse", "HEAD")
	ctx := context.Background()
	if err := work.Push(ctx, "origin", "dev/v1", "0000000000000000000000000000000000000000"); !errors.Is(err, ErrNotTested) {
		t.Fatalf("untested sha = %v", err)
	}
	if got := must(t, remote, "rev-parse", "dev/v1"); got != base {
		t.Fatalf("remote moved to %s", got)
	}
	other := Git{Dir: filepath.Join(t.TempDir(), "other"), Env: identity()}
	must(t, Git{Dir: filepath.Dir(other.Dir), Env: identity()}, "clone", "-b", "dev/v1", remote.Dir, other.Dir)
	commit(t, other, "c.txt", "c\n")
	must(t, other, "push", "origin", "dev/v1")
	theirs := must(t, other, "rev-parse", "HEAD")
	err := work.Push(ctx, "origin", "dev/v1", tested)
	if !errors.Is(err, ErrNotFastForward) || !strings.Contains(err.Error(), "fast-forward") {
		t.Fatalf("diverged remote = %v, want ErrNotFastForward", err)
	}
	if got := must(t, remote, "rev-parse", "dev/v1"); got != theirs {
		t.Errorf("their commit overwritten: remote at %s", got)
	}
	must(t, work, "fetch", "-q", "origin", "dev/v1")
	must(t, work, "reset", "-q", "--hard", "origin/dev/v1")
	must(t, work, "merge", "-q", "--no-edit", "task/y")
	tested = must(t, work, "rev-parse", "HEAD")
	if err := work.Push(ctx, "origin", "dev/v1", tested); err != nil {
		t.Fatal(err)
	}
	if got := must(t, remote, "rev-parse", "dev/v1"); got != tested {
		t.Errorf("remote = %s, want tested %s", got, tested)
	}
}

// treeCI judges the CI branch by its content: a tree holding bad.txt fails.
type treeCI struct {
	r        *rig
	mu       sync.Mutex
	attempts map[string]int
	ids      []string
}

func (c *treeCI) Runs(ctx context.Context, _ string) ([]Run, error) {
	out, err := c.r.remote.Run(ctx, "rev-parse", "ci/dev")
	if err != nil {
		return nil, err
	}
	sha := strings.TrimSpace(out)
	_, bad := c.r.remote.Run(ctx, "cat-file", "-e", sha+":bad.txt")
	c.mu.Lock()
	defer c.mu.Unlock()
	if bad != nil { // bad.txt absent
		return []Run{c.run(sha, "success")}, nil
	}
	return []Run{c.run(sha, "failure")}, nil
}

func (c *treeCI) run(sha, concl string) Run {
	i := -1
	for j, s := range c.ids {
		if s == sha {
			i = j
		}
	}
	if i < 0 {
		c.ids = append(c.ids, sha)
		i = len(c.ids) - 1
	}
	return Run{ID: int64(100 + i), Name: "test", Event: "push", Status: "completed", Conclusion: concl, Number: i + 1, Attempt: c.attempts[sha] + 1, SHA: sha, Created: c.r.clk.Now()}
}

func (c *treeCI) Rerun(_ context.Context, id int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.attempts[c.ids[id-100]]++
	return nil
}

func (c *treeCI) FailedLogs(context.Context, int64) ([]string, error) { return nil, nil }

// test:ship-batch-ci-failure-falls-back (D-344): when CI rejects a batch of
// branches the ship retries them one by one under the same lock: the good branch
// still ships, the bad one is named, and the exit code is the CI failure.
func TestShipBatchCiFailureFallsBack(t *testing.T) {
	r := newRig(t)
	r.NoDeploy = true
	r.taskBranch(t, "task/bad", "bad.txt", "b\n")
	r.taskBranch(t, "task/good", "good.txt", "g\n")
	r.Ship.CI = &treeCI{r: r, attempts: map[string]int{}}
	r.dep.current = []Current{{Healthy: true}}
	t.Cleanup(drive(r.clk, 20*time.Second))
	if code := r.run(t, "task/bad", "task/good"); code != 20 {
		t.Fatalf("exit %d, want 20:\n%s", code, r.out)
	}
	dev := must(t, r.remote, "rev-parse", "dev/v1")
	if !r.hasFile(t, r.remote, dev, "good.txt") || r.hasFile(t, r.remote, dev, "bad.txt") {
		t.Errorf("origin dev must hold the good branch only:\n%s", r.out)
	}
	out := r.out.String()
	for _, want := range []string{"batch failed, retrying one by one", "task/bad: failed", "task/good: shipped"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
}
