package note

import (
	"context"
	"errors"
	"regexp"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

// ErrAskUnknown and ErrAskClosed are what an explicit ask id can be wrong about.
var (
	ErrAskUnknown = errors.New("note: no such ask")
	ErrAskClosed  = errors.New("note: ask is not open")
)

// Lookup reads one ask; ask.Store.Get has this shape. Any error means "no such ask".
type Lookup func(ctx context.Context, id string) (ask.Row, error)

var askRef = regexp.MustCompile(`(?:^|[^A-Za-z0-9_-])(Q-[A-Za-z0-9_-]+-[0-9]+)`)

// Pick finds the ask a note is about (D-516). An explicit id wins: it must exist
// (ErrAskUnknown) and be open (ErrAskClosed, with the row so the caller can say
// how it ended). Otherwise the ask ids named in the text count only when exactly
// one of them is an open ask; unknown and closed ones are ignored. The row
// is zero when the note is about no ask.
func Pick(ctx context.Context, get Lookup, explicit, text string) (ask.Row, error) {
	if explicit != "" {
		r, err := get(ctx, explicit)
		if err != nil {
			return ask.Row{}, errors.Join(ErrAskUnknown, err)
		}
		if r.Status != "open" {
			return r, ErrAskClosed
		}
		return r, nil
	}
	seen := map[string]bool{}
	var open []ask.Row
	for _, m := range askRef.FindAllStringSubmatch(text, -1) {
		id := m[1]
		if seen[id] {
			continue
		}
		seen[id] = true
		if r, err := get(ctx, id); err == nil && r.Status == "open" {
			open = append(open, r)
		}
	}
	if len(open) != 1 {
		return ask.Row{}, nil
	}
	return open[0], nil
}
