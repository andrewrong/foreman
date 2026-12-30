package check

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// holdCommand is a real command that says it is running, then blocks on a
// fifo until the test releases it, so the injected clock can pass time
// while it runs. It returns the release function.
func holdCommand(t *testing.T, root, name string) (script string, release func(adv func())) {
	t.Helper()
	ready, gate := filepath.Join(root, name+".ready"), filepath.Join(root, name+".gate")
	for _, f := range []string{ready, gate} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script = "echo up > " + ready + "; read x < " + gate + "; true"
	return script, func(adv func()) {
		f, err := os.Open(ready)
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = bufio.NewReader(f).ReadString('\n')
		f.Close()
		adv()
		g, err := os.OpenFile(gate, os.O_WRONLY, 0)
		if err != nil {
			t.Error(err)
			return
		}
		g.Close()
	}
}

// test:check-records-command-times (D-541 3): every L0 and acceptance command of a
// check run, passed or failed, leaves its label, start, wall time and exit in the Run
// directory; the label carries no host path. The clock is the injected fake, advanced
// while a real command blocks.
func TestCheckRecordsCommandTimes(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	fake := clock.NewFake(time.Unix(1_800_000_000, 0))
	w.env.Clock = fake
	w.env.L0Timeout = time.Hour
	l0, release := holdCommand(t, w.root, "l0")
	acc, releaseAcc := holdCommand(t, w.root, "acc")
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", l0}}
	req.Acceptance = []AcceptanceItem{{ID: "A1", Command: acc}}
	done := make(chan model.Event, 1)
	go func() {
		ev, _ := Run(context.Background(), w.env, req)
		done <- ev
	}()
	release(func() { fake.Advance(7 * time.Second) })
	releaseAcc(func() { fake.Advance(3 * time.Second) })
	if ev := <-done; ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, want pass", ev)
	}
	raw, err := os.ReadFile(filepath.Join(req.RunDir, model.CmdTimesFile))
	if err != nil {
		t.Fatalf("no command times in the run dir: %v", err)
	}
	got := model.ParseCmdTimes(string(raw))
	var l0Dur, accDur int64
	for _, c := range got {
		if strings.Contains(c.Label, w.root) {
			t.Errorf("label %q carries a host path", c.Label)
		}
		if c.CPUMS <= 0 || c.Kind != "other" {
			t.Errorf("command without CPU or category: %+v", c)
		}
		if want := map[string]int64{"l0": time.Hour.Milliseconds()}[c.Phase]; c.LimitMS != want { // D-695: only L0 has l0_budget.timeout
			t.Errorf("%+v: limit %d, want %d", c, c.LimitMS, want)
		}
		switch c.Phase {
		case "l0":
			if strings.HasPrefix(c.Label, "sh ") {
				l0Dur = c.DurMS
			}
		case "acceptance":
			accDur = max(accDur, c.DurMS)
		}
	}
	if l0Dur != 7000 || accDur != 3000 {
		t.Errorf("l0 %dms acceptance %dms, want 7000 and 3000; entries %+v", l0Dur, accDur, got)
	}
}

// A failed check keeps its timings too, with the failing exit.
func TestCheckRecordsCommandTimesOnFailure(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", "exit 3"}}
	if ev, _ := Run(context.Background(), w.env, req); ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, want check_fail", ev)
	}
	raw, err := os.ReadFile(filepath.Join(req.RunDir, model.CmdTimesFile))
	if err != nil {
		t.Fatalf("no command times for a failed check: %v", err)
	}
	var exits []int
	for _, c := range model.ParseCmdTimes(string(raw)) {
		exits = append(exits, c.Exit)
	}
	if len(exits) == 0 || exits[len(exits)-1] != 3 {
		t.Errorf("exits %v, want the last to be 3", exits)
	}
}
