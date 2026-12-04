package ask

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// ErrUnknownAsk is returned for a tap on an id that is not in the store.
var ErrUnknownAsk = errors.New("ask: unknown ask id")

// Store reads asks and the notify queue of work.db. The only thing it writes
// is the queue's sent marker: ask state itself is Transition's.
type Store struct {
	DB    *sqlite.DB
	Clock clock.Clock
}

// Row is an ask with the state a tap is judged against.
type Row struct {
	Ask
	Status, Answer string
}

// Notice is one unsent notify_queue message (alert_starved, notify effects).
type Notice struct {
	ID                        int64
	Kind, ReqID, Subject, Msg string
	Parts                     int // parts already delivered (D-199)
}

const askColumns = `id, req_id, h_item, subject, what, changes, checked, options, recommended, status, COALESCE(answer, ''), COALESCE(category, ''), COALESCE(content, '')`

func scanAsk(row interface{ Scan(...any) error }) (Row, error) {
	var r Row
	var opts, content string
	if err := row.Scan(&r.ID, &r.ReqID, &r.HItem, &r.Subject, &r.What, &r.Changes, &r.Checked, &opts,
		&r.Recommended, &r.Status, &r.Answer, &r.Category, &content); err != nil {
		return Row{}, err
	}
	var raw []model.AskOption
	if err := json.Unmarshal([]byte(opts), &raw); err != nil {
		return Row{}, fmt.Errorf("ask %s: options: %w", r.ID, err)
	}
	for _, o := range raw {
		r.Options = append(r.Options, Option(o))
	}
	if content != "" {
		var c struct {
			Title, Situation string
			Facts            []model.AskFact
			Inferred         []string
		}
		if err := json.Unmarshal([]byte(content), &c); err != nil {
			return Row{}, fmt.Errorf("ask %s: content: %w", r.ID, err)
		}
		r.Title, r.Situation, r.Facts, r.Inferred = c.Title, c.Situation, c.Facts, c.Inferred
	}
	return r, nil
}

// Get returns one ask by id, whatever its status.
func (s Store) Get(ctx context.Context, id string) (Row, error) {
	var r Row
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		r, err = scanAsk(tx.QueryRowContext(ctx, `SELECT `+askColumns+` FROM asks WHERE id = ?`, id))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, ErrUnknownAsk
	}
	return r, err
}

// Open returns every open ask, technical holds included, oldest first: the
// list `foreman asks` shows to whoever answers from the command line.
func (s Store) Open(ctx context.Context) ([]Row, error) {
	var out []Row
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+askColumns+` FROM asks WHERE status = 'open' ORDER BY COALESCE(sent_at, ''), id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanAsk(rows)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return rows.Err()
	})
	return out, err
}

// Unsent returns the open asks that no message has been sent for yet. The asks
// of technical holds (H5, H7) are left out: they are for the development
// session, not the owner's chat (D-110 2); they stay open and answerable.
func (s Store) Unsent(ctx context.Context) ([]Ask, error) {
	var out []Ask
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+askColumns+` FROM v_open_asks a
			WHERE NOT EXISTS (SELECT 1 FROM notify_queue n WHERE n.kind = 'ask' AND n.subject = a.id
				AND (n.sent_at IS NOT NULL OR n.failed_at IS NOT NULL))
			AND a.h_item NOT IN `+model.DevHoldsSQL()+`
			ORDER BY sent_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			r, err := scanAsk(rows)
			if err != nil {
				return err
			}
			out = append(out, r.Ask)
		}
		return rows.Err()
	})
	return out, err
}

// DueReminders returns the open asks of blueprint requirements that are
// handed off, whose last send (the ask's creation, or its last reminder) is at
// least every ago. Reminder is the count of the send to make (D-265). The time
// and count are columns of the ask, so a restart keeps them. Cancelling or
// resuming the requirement closes its asks, which ends the reminders.
func (s Store) DueReminders(ctx context.Context, every time.Duration) ([]Ask, error) {
	now := s.Clock.Now()
	var out []Ask
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT `+askColumns+`, COALESCE(reminded_at, sent_at, ''), remind_count FROM asks
			WHERE status = 'open' AND req_id IN (`+handedOffSQL+`)
			AND NOT EXISTS (SELECT 1 FROM notify_queue n WHERE n.kind = 'handoff' AND n.req_id = asks.req_id
				AND n.sent_at IS NULL AND n.failed_at IS NULL)
			ORDER BY sent_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var last string
			var n int
			r, err := scanAsk(withExtra{rows, []any{&last, &n}})
			if err != nil {
				return err
			}
			at, perr := time.Parse(timeLayout, last)
			if perr != nil || now.Sub(at) < every {
				continue
			}
			r.Ask.Reminder = n + 1
			out = append(out, r.Ask)
		}
		return rows.Err()
	})
	return out, err
}

const handedOffSQL = `SELECT id FROM requirements WHERE flow = 'blueprint' AND json_extract(bp, '$.state') = 'handed_off'`

// HandoffAsk returns the open hand-off ask of a requirement, whose buttons the
// hand-off notice carries (D-271); false when there is none.
func (s Store) HandoffAsk(ctx context.Context, reqID string) (Ask, bool, error) {
	var r Row
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		var err error
		r, err = scanAsk(tx.QueryRowContext(ctx, `SELECT `+askColumns+` FROM asks
			WHERE status = 'open' AND req_id = ? AND req_id IN (`+handedOffSQL+`) ORDER BY id DESC LIMIT 1`, reqID))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Ask{}, false, nil
	}
	return r.Ask, err == nil, err
}

// MarkHandoffSent stamps the hand-off notice as sent and, in the same
// transaction, the ask it carried: the ask counts as sent now, so its first
// reminder is due one interval from this moment (D-271).
func (s Store) MarkHandoffSent(ctx context.Context, noticeID int64, askID string) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE notify_queue SET sent_at = ? WHERE id = ?`, now, noticeID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE asks SET sent_at = ? WHERE id = ? AND status = 'open'`, now, askID)
		return err
	})
}

// MarkHandoffFailed marks the hand-off notice failed for good and starts the
// ask's reminder clock at that moment, so the owner still gets the buttons with
// the first reminder, ask_remind_every after the failure (D-271).
func (s Store) MarkHandoffFailed(ctx context.Context, noticeID int64, askID string) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE notify_queue SET failed_at = ? WHERE id = ?`, now, noticeID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE asks SET sent_at = ? WHERE id = ? AND status = 'open' AND reminded_at IS NULL`, now, askID)
		return err
	})
}

// withExtra scans the ask columns and then the extra destinations.
type withExtra struct {
	rows  interface{ Scan(...any) error }
	extra []any
}

func (w withExtra) Scan(dest ...any) error { return w.rows.Scan(append(dest, w.extra...)...) }

// MarkReminded records that reminder a.Reminder of a went out. It only counts
// from the count it was read at, so a second pump cannot double-count.
func (s Store) MarkReminded(ctx context.Context, a Ask) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE asks SET reminded_at = ?, remind_count = remind_count + 1 WHERE id = ? AND remind_count = ? AND status = 'open'`,
			now, a.ID, a.Reminder-1)
		return err
	})
}

// OpenCount is the number of open asks. Every pending count (Telegram, CLI,
// web) reads the v_open_asks view and nothing else (D-012, D-071).
func (s Store) OpenCount(ctx context.Context) (n int, err error) {
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM v_open_asks`).Scan(&n)
	})
	return n, err
}

// MarkAskSent records that the message for a went out, so a restart does not
// send it again.
func (s Store) MarkAskSent(ctx context.Context, a Ask) error {
	return s.askRow(ctx, a, "sent_at", 0)
}

// MarkAskFailed records that Telegram refused the message for a for good, so
// it is not sent again, not even after a restart (D-199). The ask itself stays
// open and answerable by other means.
func (s Store) MarkAskFailed(ctx context.Context, a Ask) error {
	return s.askRow(ctx, a, "failed_at", 0)
}

// SetAskParts records how many parts of the message for a are delivered.
func (s Store) SetAskParts(ctx context.Context, a Ask, done int) error {
	return s.askRow(ctx, a, "", done)
}

// AskParts is how many parts of the message for a are already delivered.
func (s Store) AskParts(ctx context.Context, a Ask) (n int, err error) {
	err = s.DB.Read(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT parts_sent FROM notify_queue WHERE kind = 'ask' AND subject = ?`, a.ID).Scan(&n)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	return n, err
}

// askRow writes the ask's queue row, creating it on the first write. stamp
// names a time column to set ("sent_at", "failed_at"); with no stamp, parts is
// the delivered part count (it never goes down).
func (s Store) askRow(ctx context.Context, a Ask, stamp string, parts int) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at, parts_sent)
			SELECT 'ask', ?, ?, '', ?, 0 WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = 'ask' AND subject = ?)`,
			a.ReqID, a.ID, now, a.ID)
		if err != nil {
			return err
		}
		if stamp == "" {
			_, err = tx.ExecContext(ctx, `UPDATE notify_queue SET parts_sent = MAX(parts_sent, ?) WHERE kind = 'ask' AND subject = ?`, parts, a.ID)
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE notify_queue SET `+stamp+` = ? WHERE kind = 'ask' AND subject = ?`, now, a.ID)
		return err
	})
}

// Notices returns the unsent queue messages, oldest first, except the "your
// requirement was parked" notice (H17) of a requirement whose open ask is a
// technical hold (D-110 2).
func (s Store) Notices(ctx context.Context) ([]Notice, error) {
	var out []Notice
	err := s.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, kind, COALESCE(req_id, ''), subject, message, parts_sent FROM notify_queue
			WHERE sent_at IS NULL AND failed_at IS NULL AND kind <> 'ask'
			AND NOT (kind = 'notify' AND EXISTS (SELECT 1 FROM v_open_asks a
				WHERE a.req_id = notify_queue.req_id AND a.h_item IN `+model.DevHoldsSQL()+`))
			ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n Notice
			if err := rows.Scan(&n.ID, &n.Kind, &n.ReqID, &n.Subject, &n.Msg, &n.Parts); err != nil {
				return err
			}
			out = append(out, n)
		}
		return rows.Err()
	})
	return out, err
}

// MarkNoticeSent stamps a queue message as sent.
func (s Store) MarkNoticeSent(ctx context.Context, id int64) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notify_queue SET sent_at = ? WHERE id = ?`, now, id)
		return err
	})
}

// SetNoticeParts records how many parts of a queue message are delivered.
func (s Store) SetNoticeParts(ctx context.Context, id int64, done int) error {
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notify_queue SET parts_sent = MAX(parts_sent, ?) WHERE id = ?`, done, id)
		return err
	})
}

// MarkNoticeFailed stamps a queue message Telegram refused for good, so it is
// not sent again, not even after a restart (D-199).
func (s Store) MarkNoticeFailed(ctx context.Context, id int64) error {
	now := s.Clock.Now().UTC().Format(timeLayout)
	return s.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE notify_queue SET failed_at = ? WHERE id = ?`, now, id)
		return err
	})
}
