package lifecycle

import "testing"

// Only the same signature in a row counts; a success or another signature
// starts the count over, and a reported step starts over too.
func TestTickErrorRepeatCounts(t *testing.T) {
	var tr Tracker
	steps := []struct {
		fn   func() bool
		want bool
	}{
		{func() bool { return tr.Failed("s1", "a", 2) }, false},
		{func() bool { return tr.Failed("s1", "b", 2) }, false},
		{func() bool { return tr.Failed("s1", "b", 2) }, true},
		{func() bool { return tr.Failed("s1", "b", 2) }, false},
		{func() bool { tr.OK("s1"); return tr.Failed("s1", "b", 2) }, false},
		{func() bool { return tr.Failed("s2", "b", 2) }, false},
		{func() bool { return tr.Failed("s1", "b", 2) }, true},
	}
	for i, s := range steps {
		if got := s.fn(); got != s.want {
			t.Fatalf("step %d: %v, want %v", i, got, s.want)
		}
	}
}
