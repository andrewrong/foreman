package meter

import (
	"sort"
	"time"
)

// ModelWindow is the latest reading of one model quota window with what the
// harness reported next to the percentage (D-515): the window status and the
// state of the extra-usage credits. UsedPct is 0-100, Window "5h" or "7d".
type ModelWindow struct {
	Harness, Account, Window string
	UsedPct                  int64
	ResetsAt, MeasuredAt     time.Time
	Status                   string // allowed, allowed_warning, rejected, ...
	OverageStatus            string
	OverageReason            string
	UsingOverage             bool
	Source                   string // which window or session sent the reading (D-527)
}

// StaleAfter is how old a model quota reading may be before it no longer tells
// what is left.
const StaleAfter = 30 * time.Minute

// Resource is the meter resource name of the window.
func (w ModelWindow) Resource() string {
	return "model/" + w.Harness + "/" + w.Account + "/" + w.Window
}

// SetModelSink registers the function told of every window a live event
// updated (persistence, D-515). Restored windows are not sunk again.
func (s *Store) SetModelSink(f func(ModelWindow)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sink = f
}

// ObserveModel merges one window reading into the store and tells the sink
// about the result (D-521). The rule does not depend on arrival order: within
// one window (same reset time) usage only rises, so the larger percent is kept;
// a later reset time is a new window and replaces; an older one is dropped.
// When a reset time is unknown the newer measurement wins (D-515). The whole
// merge and its sink call are serialized, so the persisted row is always the
// last merged state. It returns the stored window afterwards and whether w was
// kept; a dropped reading (D-527) leaves the stored window as it was.
func (s *Store) ObserveModel(w ModelWindow) (ModelWindow, bool) {
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	s.mu.Lock()
	cur, ok := s.windows[w.Resource()]
	merged, keep := mergeWindow(cur, ok, w)
	if keep {
		s.windows[merged.Resource()] = merged
		s.readings[merged.Resource()] = Reading{Resource: merged.Resource(), Capacity: 100, Used: merged.UsedPct,
			ResetsAt: merged.ResetsAt, MeasuredAt: merged.MeasuredAt, Source: merged.Harness + ":quota"}
	}
	sink := s.sink
	s.mu.Unlock()
	if !keep {
		return cur, false
	}
	if sink != nil {
		sink(merged)
	}
	return merged, true
}

// mergeWindow applies the D-521 rule; keep is false when next changes nothing.
func mergeWindow(cur ModelWindow, ok bool, next ModelWindow) (merged ModelWindow, keep bool) {
	if !ok {
		return next, true
	}
	if cur.ResetsAt.IsZero() || next.ResetsAt.IsZero() {
		return next, !cur.MeasuredAt.After(next.MeasuredAt)
	}
	switch {
	case next.ResetsAt.Before(cur.ResetsAt):
		return cur, false
	case next.ResetsAt.After(cur.ResetsAt):
		return next, true
	}
	merged = next
	if cur.MeasuredAt.After(next.MeasuredAt) {
		merged = cur
	}
	merged.UsedPct = max(cur.UsedPct, next.UsedPct)
	return merged, true
}

// RestoreModel loads windows persisted before a restart. They keep their
// measurement time, so staleness is judged as if the daemon had never
// stopped, and they never replace a newer reading.
func (s *Store) RestoreModel(ws []ModelWindow) {
	for _, w := range ws {
		s.Observe(Reading{Resource: w.Resource(), Capacity: 100, Used: w.UsedPct, ResetsAt: w.ResetsAt,
			MeasuredAt: w.MeasuredAt, Source: w.Harness + ":restored"})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, w := range ws {
		if cur, ok := s.windows[w.Resource()]; ok && cur.MeasuredAt.After(w.MeasuredAt) {
			continue
		}
		s.windows[w.Resource()] = w
	}
}

// ModelWindows returns the latest model windows, sorted by resource.
func (s *Store) ModelWindows() []ModelWindow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ModelWindow, 0, len(s.windows))
	for _, w := range s.windows {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Resource() < out[j].Resource() })
	return out
}
