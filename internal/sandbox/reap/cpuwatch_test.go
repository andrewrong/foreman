package reap

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// blocker starts a real process that lives until its stdin closes, and
// returns a channel closed when it is gone.
func blocker(t *testing.T) (pid int, gone <-chan struct{}) {
	t.Helper()
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{"FM_TEST_BLOCK=1"}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { _ = cmd.Wait(); close(done) }()
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill() })
	return cmd.Process.Pid, done
}

func isGone(ch <-chan struct{}, wait time.Duration) bool {
	ctx, cancel := context.WithTimeout(context.Background(), wait) // hang-guard
	defer cancel()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

type watchRig struct {
	fake  *clock.Fake
	hot   atomic.Bool
	stop  chan struct{}
	mu    sync.Mutex
	notes []string
}

// startWatch runs a Watch of two real processes: a runaway "yes" and an agent
// CLI "claude", both reported at 99% CPU while rig.hot is set.
func startWatch(t *testing.T) (*watchRig, int, <-chan struct{}, <-chan struct{}) {
	t.Helper()
	runaway, runawayGone := blocker(t)
	agent, agentGone := blocker(t)
	r := &watchRig{fake: clock.NewFake(time.Unix(1_000_000, 0)), stop: make(chan struct{})}
	r.hot.Store(true)
	w := Watch{
		Clock: r.fake, SID: 4242, Percent: 90, After: 10 * time.Minute, Interval: time.Minute,
		Sample: func() ([]Proc, error) {
			c := 1.0
			if r.hot.Load() {
				c = 99
			}
			return []Proc{{Pid: runaway, CPU: c, Comm: "/usr/bin/yes"}, {Pid: agent, CPU: c, Comm: "claude"}}, nil
		},
		Note: func(s string) { r.mu.Lock(); r.notes = append(r.notes, s); r.mu.Unlock() },
	}
	done := make(chan struct{})
	go func() { w.Run(r.stop); close(done) }()
	t.Cleanup(func() { close(r.stop); <-done })
	return r, runaway, runawayGone, agentGone
}

// tick takes n samples and returns once the last one has been judged: the watch
// sets its next timer only after that.
func (r *watchRig) tick(n int) {
	for i := 0; i < n; i++ {
		r.fake.AdvanceWhenBlocked(1, time.Minute)
	}
	r.fake.BlockUntil(1)
}

// D-443: a session descendant that is not an agent CLI or a build/test runner
// and stays at the CPU threshold for longer than the limit is killed, with a
// trace line; the agent CLI at the same load is left alone.
func TestCpuWatchKillsSustainedRunaway(t *testing.T) {
	r, runaway, gone, agentGone := startWatch(t)
	r.tick(11) // first seen at minute 1: after minute 11 it has run exactly 10 minutes, not more
	if isGone(gone, 200*time.Millisecond) {
		t.Fatal("killed before the limit passed")
	}
	r.tick(1)
	if !isGone(gone, 20*time.Second) {
		t.Fatalf("runaway %d survived past the limit", runaway)
	}
	if isGone(agentGone, 200*time.Millisecond) {
		t.Fatal("the agent CLI was killed")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.notes) != 1 || !containsAll(r.notes[0], "yes", "90") {
		t.Fatalf("notes = %q, want one line naming the process and the threshold", r.notes)
	}
}

// A dip below the threshold restarts the count: only a continuous run counts.
func TestCpuWatchDipResetsTheCount(t *testing.T) {
	r, _, gone, _ := startWatch(t)
	r.tick(8)
	r.hot.Store(false)
	r.tick(1)
	r.hot.Store(true)
	r.tick(10) // ten minutes since the dip, not more than ten
	if isGone(gone, 200*time.Millisecond) {
		t.Fatal("killed although the load was not continuous")
	}
}

func containsAll(s string, parts ...string) bool {
	for _, p := range parts {
		if !strings.Contains(s, p) {
			return false
		}
	}
	return true
}

// The real sampler lists the members of a session with their command name and
// a CPU reading.
func TestSampleSessionListsMembers(t *testing.T) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = []string{"FM_TEST_BLOCK=1"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	got, err := sampleSession(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Pid != cmd.Process.Pid || filepath.Base(got[0].Comm) != filepath.Base(os.Args[0]) || got[0].CPU < 0 {
		t.Fatalf("sample = %+v, want the one member %d (%s)", got, cmd.Process.Pid, os.Args[0])
	}
}

func TestCpuExemptNames(t *testing.T) {
	for _, c := range []string{"claude", "/x/bin/codex", "go", "/usr/local/go/pkg/tool/compile", "foo.test", "node"} {
		if !exempt(c) {
			t.Errorf("%q is a runner, must be exempt", c)
		}
	}
	for _, c := range []string{"yes", "/usr/bin/yes", "stress", "python3"} {
		if exempt(c) {
			t.Errorf("%q must not be exempt", c)
		}
	}
}
