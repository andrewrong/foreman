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
}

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

// noteWindows keeps the windows of one event (never over a newer one) and
// tells the sink about those it kept.
func (s *Store) noteWindows(ws []ModelWindow) {
	s.mu.Lock()
	var kept []ModelWindow
	for _, w := range ws {
		if cur, ok := s.windows[w.Resource()]; ok && cur.MeasuredAt.After(w.MeasuredAt) {
			continue
		}
		s.windows[w.Resource()] = w
		kept = append(kept, w)
	}
	sink := s.sink
	s.mu.Unlock()
	if sink == nil {
		return
	}
	sort.Slice(kept, func(i, j int) bool { return kept[i].Window < kept[j].Window })
	for _, w := range kept {
		sink(w)
	}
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
