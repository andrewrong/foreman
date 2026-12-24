package session

import (
	"context"
)

// PackLimit is the pack count above which a fetch repacks the mirror.
func (m *Mirror) PackLimit() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.packLimit
}

// maintain repacks the mirror when it holds more packs than PackLimit (D-603):
// every git process reading the mirror, or a clone --shared borrower of it,
// opens every pack. See git.Runner.RepackAbove for why it keeps unreachable
// objects. The caller holds the fetch gate.
func (m *Mirror) maintain(ctx context.Context) {
	m.r.RepackAbove(ctx, m.Dir, m.Dir, m.PackLimit())
}
