package session

import (
	"context"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// PackCount is how many packs the mirror holds.
func (m *Mirror) PackCount() int { return git.PackCount(m.Dir) }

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
func (m *Mirror) maintain(ctx context.Context) error {
	return m.r.RepackAbove(ctx, m.Dir, m.Dir, m.PackLimit())
}
