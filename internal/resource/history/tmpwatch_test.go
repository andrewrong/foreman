package history

import (
	"strings"
	"testing"
	"time"
)

type fakeTmp struct {
	free  int
	cache int64
	reads int
}

func (f *fakeTmp) FreePercent() (int, bool) { return f.free, true }
func (f *fakeTmp) CacheBytes() int64        { f.reads++; return f.cache }
func (f *fakeTmp) VolumeFree() (int, bool)  { return f.free, true }

// test:tmp-low-watermark-holds-and-notifies (D-569): free space of the tmp root
// below 15% holds new sessions and tells the owner once (after quiet hours if
// need be); it lifts by itself once free space is back to 20%.
func TestTmpLowWatermarkHoldsAndNotifies(t *testing.T) {
	r := newWatchRig(t)
	g := &fakeTmp{free: 40}
	r.w.Tmp = g
	if n := r.tick(); n != 0 || r.w.TmpLow() {
		t.Fatalf("40%% free: %d notices, low=%v", n, r.w.TmpLow())
	}
	r.quiet, g.free = true, 14
	if n := r.tick(); n != 0 || !r.w.TmpLow() {
		t.Fatalf("14%% free in quiet hours: %d notices, low=%v; want a hold and no notice yet", n, r.w.TmpLow())
	}
	r.quiet = false
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[0], "14%") {
		t.Fatalf("after quiet hours: %d notices %q, want one naming 14%%", n, r.notice)
	}
	if n := r.tick(); n != 0 {
		t.Fatalf("a second notice for the same occurrence: %q", r.notice)
	}
	g.free = 17
	r.tick()
	if !r.w.TmpLow() {
		t.Fatal("17% is between the marks: the hold must stay")
	}
	g.free = 20
	r.tick()
	if r.w.TmpLow() {
		t.Fatal("20% free must lift the hold")
	}
	g.free = 10
	if n := r.tick(); n != 1 || !r.w.TmpLow() {
		t.Fatalf("a new low: %d notices, low=%v", n, r.w.TmpLow())
	}
	var nilW *Watcher
	if nilW.TmpLow() {
		t.Fatal("no watcher holds nothing")
	}
}

// test:tmp-gocache-over-limit-notifies (D-569): a shared Go build cache above
// 6 GiB (the trim's cap) is reported once; the directory is measured at most
// every 10 minutes. The notice never asks for manual handling (D-606): it says
// foreman trims by itself and retries while something holds the cache.
func TestTmpGocacheOverLimitNotifies(t *testing.T) {
	r := newWatchRig(t)
	g := &fakeTmp{free: 90, cache: 7 << 30}
	r.w.Tmp = g
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[0], "gocache") {
		t.Fatalf("notices %q, want one naming gocache", r.notice)
	}
	for _, bad := range []string{"手动", "不会自动清理"} {
		if strings.Contains(r.notice[0], bad) {
			t.Errorf("notice %q asks for manual handling (%q)", r.notice[0], bad)
		}
	}
	for _, want := range []string{"自动", "重试", "占用"} {
		if !strings.Contains(r.notice[0], want) {
			t.Errorf("notice %q lacks %q: it must say what holds the cache and that foreman retries", r.notice[0], want)
		}
	}
	r.clk.Advance(time.Minute)
	if n := r.tick(); n != 0 || g.reads != 1 {
		t.Fatalf("a minute later: %d notices, %d measurements, want 0 and 1", n, g.reads)
	}
	r.clk.Advance(11 * time.Minute)
	if n := r.tick(); n != 0 || g.reads != 2 {
		t.Fatalf("after 12 minutes: %d notices, %d measurements, want 0 and 2", n, g.reads)
	}
	g.cache = 1 << 30
	r.clk.Advance(11 * time.Minute)
	r.tick()
	g.cache = 8 << 30
	r.clk.Advance(11 * time.Minute)
	if n := r.tick(); n != 1 {
		t.Fatalf("grown again after a drop: %d notices, want 1", n)
	}
}

// test:tmp-gocache-alert-uses-effective-cap (D-629): with the volume below 30%
// free the cache alert is at the lowered cap (3 GiB), not at 6 GiB.
func TestTmpGocacheAlertUsesEffectiveCap(t *testing.T) {
	r := newWatchRig(t)
	g := &fakeTmp{free: 40, cache: 4 << 30}
	r.w.Tmp = g
	if n := r.tick(); n != 0 {
		t.Fatalf("40%% free, 4 GiB: %d notices %q", n, r.notice)
	}
	g.free = 25
	if n := r.tick(); n != 1 || !strings.Contains(r.notice[0], "上限 3 GiB") {
		t.Fatalf("25%% free, 4 GiB: %d notices %q, want one naming a 3 GiB cap", n, r.notice)
	}
}
