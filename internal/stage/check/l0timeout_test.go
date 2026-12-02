package check

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:l0-command-timeout-kills-and-reports (D-195): an L0 command that outlives
// l0_budget.timeout on the injected clock is killed (the process, with its group) and the
// check ends as infra whose detail says it timed out and which carries the log so far.
// The command is a real process held on a fifo; nothing sleeps and no real clock runs.
func TestL0CommandTimeoutKillsAndReports(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ready, gate := filepath.Join(w.root, "ready"), filepath.Join(w.root, "gate")
	for _, f := range []string{ready, gate} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fake := clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.L0Timeout, w.env.Clock = 120*time.Second, fake
	req := w.req()
	// It says it is running, then blocks on a fifo nobody writes; "after" can only be printed by a command that was not killed.
	req.Commands = [][]string{{"sh", "-c", "echo before; echo up > " + ready + "; read x < " + gate + "; echo after"}}
	type result struct {
		ev  model.Event
		err error
	}
	done := make(chan result, 1)
	go func() {
		ev, err := Run(context.Background(), w.env, req)
		done <- result{ev, err}
	}()
	f, err := os.Open(ready) // returns once the command has opened its end
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bufio.NewReader(f).ReadString('\n'); err != nil {
		t.Fatal(err)
	}
	f.Close()
	select {
	case r := <-done:
		t.Fatalf("the check ended before its timeout: %+v %v", r.ev, r.err)
	default:
	}
	fake.Advance(119 * time.Second)
	select {
	case r := <-done:
		t.Fatalf("the command was cut at 119s of 120s: %+v %v", r.ev, r.err)
	default:
	}
	fake.Advance(time.Second)
	r := <-done
	if r.err != nil || r.ev.Name != model.EventInfra {
		t.Fatalf("event %+v err %v, want infra", r.ev, r.err)
	}
	if !strings.Contains(r.ev.Detail, "timed out after 2m0s") || !strings.Contains(r.ev.Detail, `"sh"`) {
		t.Errorf("detail %q does not say which command timed out and after how long", r.ev.Detail)
	}
	lines := strings.Split(r.ev.LogTail, "\n") // the first line echoes the command itself
	if !slices.Contains(lines, "before") || slices.Contains(lines, "after") {
		t.Errorf("log tail %q, want the output up to the kill and nothing after it", r.ev.LogTail)
	}
}

// A command that finishes inside the limit is not touched by it.
func TestL0CommandWithinTimeoutPasses(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	w.env.L0Timeout, w.env.Clock = 120*time.Second, clock.NewFake(time.Unix(1_800_000_000, 0))
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "exit 0"}}
	ev, err := Run(context.Background(), w.env, req)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v err %v, want check_pass", ev, err)
	}
}
