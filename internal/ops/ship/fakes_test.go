package ship

import (
	"bytes"
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

type fakeGates struct {
	mu               sync.Mutex
	fastErr, slowErr error
	fast, slow       int
	slowStarted      chan struct{} // closed when Slow starts, if non-nil
	slowRelease      chan struct{} // Slow blocks until closed, if non-nil
	input            GateInput
	onFast           func()
	red              map[string]error // per-branch red-check verdicts
	redCalls         []string
	// slowWait makes Slow run for that long on clk (or until cancelled) and
	// record in slowCtxErr whether it was cancelled.
	slowWait   time.Duration
	clk        clock.Clock
	slowCtxErr error
	slowDone   bool
	dir        string // the private worktree the run gave us (SetDir)
}

// SetDir records the private worktree the gates run in.
func (f *fakeGates) SetDir(d string) { f.mu.Lock(); f.dir = d; f.mu.Unlock() }

func (f *fakeGates) Red(_ context.Context, b Branch) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.redCalls = append(f.redCalls, b.Name)
	return f.red[b.Name]
}

func (f *fakeGates) Fast(_ context.Context, in GateInput) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fast++
	f.input = in
	if f.onFast != nil {
		f.onFast()
	}
	return f.fastErr
}

func (f *fakeGates) Slow(ctx context.Context, in GateInput) error {
	f.mu.Lock()
	f.slow++
	f.mu.Unlock()
	if f.slowStarted != nil {
		close(f.slowStarted)
	}
	if f.slowRelease != nil {
		select {
		case <-f.slowRelease:
		case <-ctx.Done():
		}
	}
	if f.slowWait > 0 {
		select {
		case <-f.clk.After(f.slowWait):
		case <-ctx.Done():
		}
		f.mu.Lock()
		f.slowCtxErr, f.slowDone = ctx.Err(), true
		f.mu.Unlock()
	}
	return f.slowErr
}

type fakeSpec struct {
	mu            sync.Mutex
	regen, lint   int
	lintErr       error
	onRegenerated func()
	dir           string
}

func (f *fakeSpec) SetDir(d string) { f.mu.Lock(); f.dir = d; f.mu.Unlock() }

func (f *fakeSpec) Regenerate(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regen++
	if f.onRegenerated != nil {
		f.onRegenerated()
	}
	return nil
}

func (f *fakeSpec) Lint(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lint++
	return f.lintErr
}

// fakeCI answers each poll from script (the last entry repeats) and records
// reruns.
type fakeCI struct {
	mu     sync.Mutex
	script [][]Run
	polls  int
	reruns []int64
	logs   []string
	failed []string // what FailedTests names
	// failedErr fails FailedTests; asked records, per call, how many reruns
	// had been requested before it.
	failedErr error
	asked     []int
	head      func() string    // SHA given to runs scripted without one
	onPoll    func(n int)      // called before the n-th poll answers
	now       func() time.Time // when set, runs are created "now" at poll time
}

func (f *fakeCI) Runs(context.Context, string) ([]Run, error) {
	f.mu.Lock()
	n := f.polls + 1
	f.mu.Unlock()
	if f.onPoll != nil {
		f.onPoll(n)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	i := min(f.polls, len(f.script)-1)
	f.polls++
	out := append([]Run(nil), f.script[i]...)
	for j := range out {
		if f.now != nil {
			out[j].Created = f.now()
		}
		if out[j].SHA == "" && f.head != nil {
			out[j].SHA = f.head()
		}
	}
	return out, nil
}

func (f *fakeCI) Rerun(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reruns = append(f.reruns, id)
	return nil
}

func (f *fakeCI) FailedLogs(context.Context, int64) ([]string, error) { return f.logs, nil }

func (f *fakeCI) FailedTests(context.Context, int64) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, len(f.reruns))
	return f.failed, f.failedErr
}

type fakeDeployer struct {
	mu       sync.Mutex
	deployed int
	// current answers each poll; the last entry repeats.
	current []Current
	// services, when set, answers each poll with one entry per service (D-498);
	// the last poll repeats.
	services [][]Current
	polls    int
	sha      func() string // fills an empty Current.SHA
	onDeploy func()
}

func (f *fakeDeployer) Deploy(context.Context) error {
	f.mu.Lock()
	f.deployed++
	f.mu.Unlock()
	if f.onDeploy != nil {
		f.onDeploy()
	}
	return nil
}

func (f *fakeDeployer) Current(context.Context) ([]Current, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.services != nil {
		i := min(f.polls, len(f.services)-1)
		f.polls++
		return append([]Current(nil), f.services[i]...), nil
	}
	i := min(f.polls, len(f.current)-1)
	f.polls++
	c := f.current[i]
	if c.SHA == "" && f.sha != nil {
		c.SHA = f.sha()
	}
	return []Current{c}, nil
}

// rig is a Ship wired to a real work clone, a fake clock and fake collaborators.
type rig struct {
	*Ship
	work, remote Git
	clk          *clock.Fake
	gates        *fakeGates
	spec         *fakeSpec
	ci           *fakeCI
	dep          *fakeDeployer
	out          *bytes.Buffer
	logDir       string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	work, remote := fixture(t)
	clk := clock.NewFake(time.Date(2026, 12, 3, 10, 0, 0, 0, time.UTC))
	r := &rig{work: work, remote: remote, clk: clk, gates: &fakeGates{}, spec: &fakeSpec{}, ci: &fakeCI{}, dep: &fakeDeployer{}, out: &bytes.Buffer{}}
	r.logDir = filepath.Join(t.TempDir(), "ship")
	r.ci.head = func() string { return must(t, remote, "rev-parse", "ci/dev") }
	r.Ship = &Ship{
		Config: Config{
			Remote: "origin", Dev: "dev/v1", CIBranch: "ci/dev",
			CIPoll: 20 * time.Second, CITimeout: 25 * time.Minute, VerifyTimeout: 2 * time.Hour,
			LockPath: filepath.Join(t.TempDir(), "ship.lock"), RecordDir: r.logDir,
		},
		Git: work, Clock: clk, CI: r.ci, Gates: r.gates, Spec: r.spec, Deploy: r.dep, Out: SyncWriter(r.out), // as shipcmd wires it: CI wait and slow gate print at once
	}
	r.Privacy = func(context.Context, string, string, string) error { return nil }
	return r
}

// taskBranch creates branch with one commit on top of dev and returns to dev.
func (r *rig) taskBranch(t *testing.T, name, file, body string) {
	t.Helper()
	must(t, r.work, "checkout", "-b", name, "dev/v1")
	commit(t, r.work, file, body)
	must(t, r.work, "checkout", "dev/v1")
}

// drive advances the fake clock by step every time something waits on it, until
// stop is called.
func drive(clk *clock.Fake, step time.Duration) (stop func()) {
	done := make(chan struct{})
	var once sync.Once
	go func() {
		for {
			select {
			case <-done:
				return
			default:
			}
			clk.BlockUntil(1)
			select {
			case <-done:
				return
			default:
			}
			clk.Advance(step) // sync-advance: BlockUntil is above the stop check
		}
	}()
	return func() { once.Do(func() { close(done) }) }
}
