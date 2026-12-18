package note

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/andrewrong/foreman/internal/notify/ask"
)

// A decision note is a note the owner answers with a button (D-528). It reuses
// the ask machinery for the message and the tap (ask.NoteCallbackData, the
// Telegram poller and its Answerer); the question is kept in main_notes, not in
// the requirement asks, because it belongs to no requirement and no state
// machine hears its answer. Its ask id is "N-<note id>".

const idPrefix = "N-"

// Default option ids of a decision note with no options of its own.
const (
	OptionApprove = "approve"
	OptionDeny    = "deny"
)

// DefaultOptions are the buttons of a decision note given no options: 批准/不批准.
func DefaultOptions() []ask.Option {
	return []ask.Option{{ID: OptionApprove, Label: "批准"}, {ID: OptionDeny, Label: "不批准"}}
}

// AskID is the ask id the owner's buttons of note id carry.
func AskID(id int64) string { return idPrefix + strconv.FormatInt(id, 10) }

// ParseAskID is the note id of an ask id made by AskID.
func ParseAskID(askID string) (int64, bool) {
	s, ok := strings.CutPrefix(askID, idPrefix)
	id, err := strconv.ParseInt(s, 10, 64)
	return id, ok && err == nil && id > 0 && AskID(id) == askID
}

// CheckOptions enforces what a decision note's buttons need: 2 or 3 options (as
// every ask, D-012), ids that fit callback data, each used once.
func CheckOptions(opts []ask.Option) error {
	if n := len(opts); n < 2 || n > 3 {
		return fmt.Errorf("%d options, want 2 or 3", n)
	}
	seen := map[string]bool{}
	for _, o := range opts {
		switch {
		case o.ID == "" || strings.ContainsAny(o.ID, "| \t\n") || len(o.ID) > 24:
			return fmt.Errorf("option id %q must be 1-24 bytes without | or spaces", o.ID)
		case strings.TrimSpace(o.Label) == "" || len(o.Label) > 60 || strings.Contains(o.Label, "\n"):
			return fmt.Errorf("option %q needs a one-line label of at most 60 bytes", o.ID)
		case seen[o.ID]:
			return fmt.Errorf("option %q twice", o.ID)
		}
		seen[o.ID] = true
	}
	return nil
}

// Label is the button label of option id, and false when opts has no such option.
func Label(opts []ask.Option, id string) (string, bool) {
	for _, o := range opts {
		if o.ID == id {
			return o.Label, true
		}
	}
	return id, false
}

// AddDecision saves a decision note and returns its id.
func (s Store) AddDecision(ctx context.Context, from, question string, opts []ask.Option) (int64, error) {
	if err := CheckOptions(opts); err != nil {
		return 0, fmt.Errorf("note: %w", err)
	}
	raw, _ := json.Marshal(opts)
	return s.add(ctx, from, question, string(raw))
}

// Ask is the owner-facing ask of decision note n; the zero Ask for a plain note.
func (n Note) Ask() ask.Ask {
	if len(n.Options) == 0 {
		return ask.Ask{}
	}
	return ask.Ask{ID: AskID(n.ID), What: n.Text, Options: n.Options}
}

// Tap applies the owner's press of option on decision note askID: it is the
// ask.Answerer fallback for the ids of notes. A note answered already, or one
// that is not a decision, reports a stale tap, not an error.
func (s Store) Tap(ctx context.Context, askID, option string) (ask.Result, error) {
	id, ok := ParseAskID(askID)
	if !ok {
		return ask.Result{}, ask.ErrUnknownAsk
	}
	var res ask.Result
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		var raw sql.NullString
		var text, answer string
		err := tx.QueryRowContext(ctx, `SELECT text, options, COALESCE(answer, '') FROM main_notes WHERE id = ?`, id).Scan(&text, &raw, &answer)
		if errors.Is(err, sql.ErrNoRows) || err == nil && !raw.Valid {
			return ask.ErrUnknownAsk
		}
		if err != nil {
			return err
		}
		n := Note{ID: id, Text: text}
		if err := json.Unmarshal([]byte(raw.String), &n.Options); err != nil {
			return fmt.Errorf("note %d: %w", id, err)
		}
		row := ask.Row{Ask: n.Ask(), Status: "open", Answer: answer}
		if answer != "" {
			row.Status = "answered"
			res = ask.Result{Ask: row, Stale: true}
			return nil
		}
		if !slices.ContainsFunc(n.Options, func(o ask.Option) bool { return o.ID == option }) {
			return fmt.Errorf("ask %s: %q is not one of its options", askID, option)
		}
		if _, err := tx.ExecContext(ctx, `UPDATE main_notes SET answer = ?, answered_at = ? WHERE id = ?`,
			option, s.Clock.Now().UTC().Format(timeLayout), id); err != nil {
			return err
		}
		res = ask.Result{Ask: row, Option: option}
		return nil
	})
	return res, err
}
