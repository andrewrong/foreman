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

// held is a real command that says it is running on one fifo and then waits for
// a line on another. The test opens both read-write before the command starts,
// so no open(2) on either side waits for the other end.
type held struct {
	script      string
	ready, gate *os.File
}

func holdCommand(t *testing.T, root, name string) held {
	t.Helper()
	open := func(suffix string) (string, *os.File) {
		p := filepath.Join(root, name+suffix)
		if err := syscall.Mkfifo(p, 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(p, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		return p, f
	}
	ready, rf := open(".ready")
	gate, gf := open(".gate")
	t.Cleanup(func() {
		_, _ = gf.WriteString("go\n") // a command still waiting ends
		_ = rf.Close()
		_ = gf.Close()
	})
	return held{script: "echo up > " + ready + "; read x < " + gate + "; true", ready: rf, gate: gf}
}

// runReturned ends a wait for a command the Run never got to.
func (h held) runReturned() { _, _ = h.ready.WriteString("returned\n") }

// release waits until the command runs, lets adv pass time and ends it.
func (h held) release(t *testing.T, adv func()) {
	t.Helper()
	if line, err := bufio.NewReader(h.ready).ReadString('\n'); line != "up\n" {
		t.Fatalf("Run returned before the command %q ran (%q, %v)", h.script, line, err)
	}
	adv()
	if _, err := h.gate.WriteString("go\n"); err != nil {
		t.Fatal(err)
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
	l0, acc := holdCommand(t, w.root, "l0"), holdCommand(t, w.root, "acc")
	req := w.req()
	req.Commands = [][]string{{"sh", "-c", l0.script}}
	req.Acceptance = []AcceptanceItem{{ID: "A1", Command: acc.script}}
	done := make(chan model.Event, 1)
	go func() {
		ev, _ := Run(context.Background(), w.env, req)
		l0.runReturned()
		acc.runReturned()
		done <- ev
	}()
	l0.release(t, func() { fake.Advance(7 * time.Second) })
	acc.release(t, func() { fake.Advance(3 * time.Second) })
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
