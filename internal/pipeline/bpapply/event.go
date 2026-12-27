package bpapply

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// completeEvent adds to ev what the sender does not know and the machine
// decides on; part is the bundle part being built before the event.
func (b *Blueprint) completeEvent(ctx context.Context, tx *sql.Tx, reqID string, ev blueprint.Event, part int) (blueprint.Event, error) {
	// A hand-off records the branch head of that moment (B97/B101 compare the
	// owner's retry with it); events that carry none (needs_action, ci and
	// merge errors) would store an empty head and every retry would read as
	// "moved" (task 334). Best effort: an unreadable head stays empty.
	if ev.Head == "" && b.Head != nil && !strings.HasPrefix(ev.Name, "owner_") {
		if head, herr := b.Head(ctx, reqID); herr == nil {
			ev.Head = head
		}
	}
	ev.Release = b.Release
	var err error
	if ev.SharedWith, err = sharedHandoff(ctx, tx, reqID, ev); err != nil {
		return ev, err
	}
	ev.EstLines, err = estLines(ctx, tx, reqID, ev.Name, part)
	return ev, err
}

// estLines is the estimate of the work event starts (D-642): the requirement's
// at draft_valid, the next part's at the review that may switch to it. 0 when
// there is none.
func estLines(ctx context.Context, tx *sql.Tx, reqID, event string, part int) (n int, err error) {
	path := "$.sizing.est_lines"
	switch event {
	case "draft_valid":
	case "review_approve":
		path = fmt.Sprintf("$.parts[%d].sizing.est_lines", part+1)
	default:
		return 0, nil
	}
	err = tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(spec, ?), 0) FROM requirements WHERE id = ?`, path, reqID).Scan(&n)
	return n, err
}
