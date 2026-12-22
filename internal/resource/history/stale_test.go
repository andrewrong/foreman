package history

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/procid"
)

type staleRig struct {
	*watchRig
	procs []procid.Stale
	file  string
}

func newStaleRig(t *testing.T) *staleRig {
	r := &staleRig{watchRig: newWatchRig(t), file: filepath.Join(t.TempDir(), "run", "stale-exe.json")}
	r.use(r.w)
	return r
}

func (r *staleRig) use(w *Watcher) {
	w.Stale = func(name string) ([]procid.Stale, error) {
		if name != "herdr" {
			return nil, nil
		}
		return r.procs, nil
	}
	w.StaleFile = r.file
}

func replaced(mt time.Time, pids ...int) []procid.Stale {
	var out []procid.Stale
	for _, p := range pids {
		out = append(out, procid.Stale{Pid: p, Exe: "/opt/herdr/herdr", ModTime: mt})
	}
	return out
}

// test:stale-herdr-notified-once (D-574): a herdr process whose program file was
// replaced produces one Chinese notice naming the pids and saying foreman will
// not restart it; further ticks, and a second process of the same upgrade, add
// nothing; a new upgrade (another file time) notifies again; so does the same
// state after it was cleared.
func TestStaleHerdrNotifiedOnce(t *testing.T) {
	r := newStaleRig(t)
	t1 := r.clk.Now()
	r.procs = replaced(t1, 4242)
	if n := r.tick(); n != 1 {
		t.Fatalf("%d notices, want 1: %q", n, r.notice)
	}
	for _, want := range []string{"herdr", "4242", "替换", "不会"} {
		if !strings.Contains(r.notice[0], want) {
			t.Fatalf("notice %q lacks %q", r.notice[0], want)
		}
	}
	r.procs = replaced(t1, 4242, 4243)
	r.clk.Advance(RepeatEvery * 3)
	if n := r.tick(); n != 0 {
		t.Fatalf("same upgrade, second process: %d notices, want 0", n)
	}
	r.procs = replaced(t1.Add(time.Hour), 4242, 4243)
	if n := r.tick(); n != 1 {
		t.Fatalf("a new upgrade: %d notices, want 1", n)
	}
	r.procs = nil
	r.tick()
	r.procs = []procid.Stale{{Pid: 7, Exe: "/opt/herdr/herdr", Gone: true}}
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[len(r.notice)-1], "删除") {
		t.Fatalf("deleted after being clean: %d notices, last %q, want one saying deleted", n, r.notice[len(r.notice)-1])
	}
}

// test:stale-herdr-waits-for-quiet-hours-and-survives-restart (D-574): nothing is
// sent in quiet hours and it is sent after them; a foremand restart (a new
// Watcher on the same state file) does not repeat a notice already sent.
func TestStaleHerdrWaitsForQuietHoursAndSurvivesRestart(t *testing.T) {
	r := newStaleRig(t)
	r.procs = replaced(r.clk.Now(), 4242)
	r.quiet = true
	if n := r.tick(); n != 0 {
		t.Fatalf("%d notices in quiet hours, want 0", n)
	}
	r.quiet = false
	if n := r.tick(); n != 1 {
		t.Fatalf("%d notices after quiet hours, want 1", n)
	}
	w2 := &Watcher{Hist: r.h, Meters: r.w.Meters, Config: r.w.Config, Clock: r.clk, Loc: time.UTC, Send: r.w.Send, Quiet: r.w.Quiet}
	r.use(w2)
	r.w = w2
	if n := r.tick(); n != 0 {
		t.Fatalf("after a restart: %d notices, want 0 (already told)", n)
	}
}
