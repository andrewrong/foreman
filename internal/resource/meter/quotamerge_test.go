package meter

import (
	"math/rand"
	"sync"
	"testing"
	"time"
)

func win(w string, used int64, resetsIn, at time.Duration) ModelWindow {
	return ModelWindow{Harness: "claude", Account: "default", Window: w, UsedPct: used,
		ResetsAt: t0().Add(resetsIn), MeasuredAt: t0().Add(at), Status: "allowed"}
}

func gotWindow(t *testing.T, s *Store, res string) ModelWindow {
	t.Helper()
	for _, w := range s.ModelWindows() {
		if w.Resource() == res {
			return w
		}
	}
	t.Fatalf("no window %s in %+v", res, s.ModelWindows())
	return ModelWindow{}
}

// test:quota-merge-rule (D-521 2): within one window the used percent only
// rises, a later reset time starts a new window, an older one is dropped.
func TestQuotaMergeRule(t *testing.T) {
	h := time.Hour
	for _, c := range []struct {
		name   string
		first  ModelWindow
		next   ModelWindow
		used   int64
		resets time.Duration
	}{
		{"same window, higher", win("5h", 30, h, 0), win("5h", 40, h, time.Minute), 40, h},
		{"same window, lower keeps the max", win("5h", 40, h, 0), win("5h", 30, h, time.Minute), 40, h},
		{"later reset replaces even when lower", win("5h", 90, h, 0), win("5h", 3, 6*h, time.Minute), 3, 6 * h},
		{"older reset is dropped", win("5h", 3, 6*h, 0), win("5h", 90, h, time.Minute), 3, 6 * h},
	} {
		s := NewStore()
		s.ObserveModel(c.first)
		s.ObserveModel(c.next)
		w := gotWindow(t, s, "model/claude/default/5h")
		if w.UsedPct != c.used || !w.ResetsAt.Equal(t0().Add(c.resets)) {
			t.Errorf("%s: used %d resets %v, want %d %v", c.name, w.UsedPct, w.ResetsAt.Sub(t0()), c.used, c.resets)
		}
		r, _ := s.Get("model/claude/default/5h")
		if r.Used != c.used || !r.ResetsAt.Equal(t0().Add(c.resets)) {
			t.Errorf("%s: gate reading %+v out of step with the window", c.name, r)
		}
	}
}

// test:quota-merge-measured-at (D-521 2): a kept reading of the same window
// refreshes measured_at (the window is confirmed current); a dropped one does not.
func TestQuotaMergeMeasuredAt(t *testing.T) {
	s := NewStore()
	s.ObserveModel(win("5h", 40, time.Hour, 0))
	s.ObserveModel(win("5h", 30, time.Hour, 5*time.Minute))
	if w := gotWindow(t, s, "model/claude/default/5h"); !w.MeasuredAt.Equal(t0().Add(5 * time.Minute)) {
		t.Errorf("measured_at = %v, want +5m", w.MeasuredAt.Sub(t0()))
	}
	s.ObserveModel(win("5h", 99, 30*time.Minute, 9*time.Minute)) // older window
	if w := gotWindow(t, s, "model/claude/default/5h"); !w.MeasuredAt.Equal(t0().Add(5*time.Minute)) || w.UsedPct != 40 {
		t.Errorf("dropped reading changed the window: %+v", w)
	}
}

// test:quota-merge-order-independent (D-521 2): the same readings in any order,
// from many goroutines at once, converge to one row per window.
func TestQuotaMergeOrderIndependent(t *testing.T) {
	h := time.Hour
	readings := []ModelWindow{
		win("5h", 10, h, 1*time.Minute), win("5h", 25, h, 2*time.Minute), win("5h", 18, h, 3*time.Minute),
		win("5h", 4, 6*h, 4*time.Minute), win("5h", 7, 6*h, 5*time.Minute), win("5h", 99, h/2, 6*time.Minute),
		win("7d", 50, 100*h, 1*time.Minute), win("7d", 52, 100*h, 2*time.Minute), win("7d", 51, 100*h, 3*time.Minute),
	}
	for seed := int64(0); seed < 20; seed++ {
		s := NewStore()
		saved := map[string]ModelWindow{}
		var mu sync.Mutex
		s.SetModelSink(func(w ModelWindow) { mu.Lock(); saved[w.Resource()] = w; mu.Unlock() })
		shuffled := append([]ModelWindow(nil), readings...)
		rand.New(rand.NewSource(seed)).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		var wg sync.WaitGroup
		for _, r := range shuffled {
			wg.Add(1)
			go func() { defer wg.Done(); s.ObserveModel(r) }()
		}
		wg.Wait()
		if w := gotWindow(t, s, "model/claude/default/5h"); w.UsedPct != 7 || !w.ResetsAt.Equal(t0().Add(6*h)) {
			t.Fatalf("seed %d: 5h = used %d resets +%v, want 7 and +6h", seed, w.UsedPct, w.ResetsAt.Sub(t0()))
		}
		if w := gotWindow(t, s, "model/claude/default/7d"); w.UsedPct != 52 {
			t.Fatalf("seed %d: 7d used %d, want 52", seed, w.UsedPct)
		}
		// what was persisted last is what the store holds.
		for res, w := range saved {
			if cur := gotWindow(t, s, res); cur.UsedPct != w.UsedPct || !cur.ResetsAt.Equal(w.ResetsAt) {
				t.Fatalf("seed %d: last saved %s = %+v, store holds %+v", seed, res, w, cur)
			}
		}
	}
}

// test:quota-stream-event-merges (D-521 2): a rate_limit_event of a coder run
// follows the same rule, so it cannot lower a window a statusLine already raised.
func TestQuotaStreamEventMerges(t *testing.T) {
	s := NewStore()
	s.ObserveModel(win("5h", 60, 2*time.Hour, 0))
	info := ClaudeRateLimitInfo{UnifiedWindows: map[string]ClaudeWindow{
		"five_hour": {Utilization: 0.5, ResetsAt: t0().Add(2 * time.Hour).Unix(), Status: "allowed"}}}
	s.IngestClaude("default", info, t0().Add(time.Minute))
	if w := gotWindow(t, s, "model/claude/default/5h"); w.UsedPct != 60 {
		t.Errorf("stream event lowered the window to %d", w.UsedPct)
	}
}
