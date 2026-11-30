package lifecycle

import "sync"

// Tracker remembers, per step, the signature of its last Tick error and how
// many times in a row it occurred. The zero value is ready; it is safe for
// concurrent use.
type Tracker struct {
	mu   sync.Mutex
	last map[string]seen
}

type seen struct {
	sig string
	n   int
}

// Failed records an error with signature sig for step and reports whether it
// is the want-th one in a row for that step; the count then starts over.
func (t *Tracker) Failed(step, sig string, want int) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.last == nil {
		t.last = map[string]seen{}
	}
	s := t.last[step]
	if s.sig != sig {
		s = seen{sig: sig}
	}
	if s.n++; s.n >= want {
		delete(t.last, step)
		return true
	}
	t.last[step] = s
	return false
}

// OK forgets step: its Tick went well.
func (t *Tracker) OK(step string) {
	t.mu.Lock()
	delete(t.last, step)
	t.mu.Unlock()
}
