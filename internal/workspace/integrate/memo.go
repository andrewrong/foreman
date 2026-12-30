package integrate

import (
	"slices"
	"sync"
)

// memoSize bounds the ranges kept: a few per open requirement.
const memoSize = 32

// memo holds at most memoSize values of ranges, dropping the oldest.
type memo struct {
	mu   sync.Mutex
	vals map[[2]string]any
	keys [][2]string // oldest first
}

// Remember answers load for the range base..head, keeping the answer when both
// ends are full object ids: it cannot change then, and the pull request's table
// is asked for on every tick while CI runs (D-697). A failure is not kept. The
// value must not be changed by its readers.
func (d *Dir) Remember(base, head string, load func() (any, error)) (any, error) {
	if !IsObjectID(base) || !IsObjectID(head) {
		return load()
	}
	m, k := &d.memo, [2]string{base, head}
	m.mu.Lock()
	v, ok := m.vals[k]
	m.mu.Unlock()
	if ok {
		return v, nil
	}
	v, err := load()
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.vals == nil {
		m.vals = map[[2]string]any{}
	}
	if _, ok := m.vals[k]; !ok {
		m.keys = append(m.keys, k)
	}
	m.vals[k] = v
	if len(m.keys) > memoSize {
		delete(m.vals, m.keys[0])
		m.keys = slices.Delete(m.keys, 0, 1)
	}
	return v, nil
}
