// Package note keeps the notes windows leave for the development window while
// it is closed (D-378): saved in work.db, open until main marks them done.
package note

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// MaxText is the longest note, in bytes: a note is a pointer, not a report.
const MaxText = 2000

const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

var (
	// ErrUnknown is returned by Done for an id that is not in the store.
	ErrUnknown = errors.New("note: unknown note id")
	// ErrDone is returned by Done for a note that is already done.
	ErrDone = errors.New("note: already done")
)

// Note is one saved note.
type Note struct {
	ID   int64
	TS   time.Time
	From string // the window that left it (FOREMAN_CALLER)
	Text string

	// Options and Answer are those of a decision note (D-528); empty for a plain one.
	Options []ask.Option
	Answer  string // the option id the owner tapped, "" until then
}

// Store reads and writes main_notes.
type Store struct {
	DB    *sqlite.DB
	Clock clock.Clock
}

// Add saves a note and returns its id.
func (s Store) Add(ctx context.Context, from, text string) (int64, error) {
	return s.add(ctx, from, text, "")
}

// add saves a note; options is the JSON of a decision note's options, "" for none.
func (s Store) add(ctx context.Context, from, text, options string) (int64, error) {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return 0, errors.New("note: the text is empty")
	case len(text) > MaxText:
		return 0, fmt.Errorf("note: the text is %d bytes, over the %d limit", len(text), MaxText)
	case !utf8.ValidString(text):
		return 0, errors.New("note: the text is not valid UTF-8")
	}
	if from = strings.TrimSpace(from); from == "" {
		from = "unknown"
	}
	var id int64
	err := s.DB.Write(ctx, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(ctx, `INSERT INTO main_notes (ts, from_window, text, options) VALUES (?, ?, ?, NULLIF(?, ''))`,
			s.Clock.Now().UTC().Format(timeLayout), from, text, options)
		if err != nil {
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// Open lists the notes not done yet, oldest first.
func (s Store) Open(ctx context.Context) ([]Note, error) {
	var out []Note
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, ts, from_window, text, COALESCE(options, ''), COALESCE(answer, '') FROM main_notes WHERE status = 'open' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n Note
			var ts, opts string
			if err := rows.Scan(&n.ID, &ts, &n.From, &n.Text, &opts, &n.Answer); err != nil {
				return err
			}
			if opts != "" {
				if err := json.Unmarshal([]byte(opts), &n.Options); err != nil {
					return fmt.Errorf("note %d: %w", n.ID, err)
				}
			}
			if n.TS, err = time.Parse(timeLayout, ts); err != nil {
				return fmt.Errorf("note %d: %w", n.ID, err)
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// Done marks an open note handled.
func (s Store) Done(ctx context.Context, id int64) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		var status string
		err := tx.QueryRowContext(ctx, `SELECT status FROM main_notes WHERE id = ?`, id).Scan(&status)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrUnknown
		}
		if err != nil {
			return err
		}
		if status == "done" {
			return ErrDone
		}
		_, err = tx.ExecContext(ctx, `UPDATE main_notes SET status = 'done', done_at = ? WHERE id = ?`,
			s.Clock.Now().UTC().Format(timeLayout), id)
		return err
	})
}

// Format renders open notes for main: one block per note, its id first. It is
// what `foreman note list` prints and what the main window is shown at start.
func Format(notes []Note, loc *time.Location) string {
	var b strings.Builder
	for i, n := range notes {
		if i > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "#%d  %s  来自 %s\n", n.ID, n.TS.In(loc).Format("2006-01-02 15:04"), n.From)
		for _, l := range strings.Split(n.Text, "\n") {
			b.WriteString("    " + l + "\n")
		}
		if len(n.Options) > 0 {
			b.WriteString("    " + decisionLine(n) + "\n")
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// decisionLine says where a decision note stands: the buttons while the owner has
// not answered, the answer after (D-528).
func decisionLine(n Note) string {
	if n.Answer == "" {
		ids := make([]string, 0, len(n.Options))
		for _, o := range n.Options {
			ids = append(ids, o.ID+"="+o.Label)
		}
		return "等待 owner 回答：" + strings.Join(ids, " / ")
	}
	label := n.Answer
	for _, o := range n.Options {
		if o.ID == n.Answer {
			label = n.Answer + "（" + o.Label + "）"
		}
	}
	return "owner 已回答：" + label
}
