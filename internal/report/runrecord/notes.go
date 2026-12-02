package runrecord

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Note kinds, in the priority order an anomaly is classified (D-194 3).
const (
	KindCIFirstFail = "ci_first_fail"
	KindManual      = "manual"
	KindRetries     = "retries"

	// RetryAnomaly is the retry count from which a requirement is an anomaly.
	RetryAnomaly = 3
	// MaxNotesPerDay caps the notes created per local day.
	MaxNotesPerDay = 3
	maxNoteRunes   = 400
	noteRetryAfter = 10 * time.Minute
)

// Fact is what the Noter is told about one anomalous requirement. It holds
// numbers only: no requirement text, no code.
type Fact struct {
	Req           string
	Outcome       string
	TotalSeconds  int64
	Retries       int
	FirstCI       string
	Interventions int
	CostUSD       float64
}

// Noter writes one short proposal (Chinese, for the owner) about the
// requirements of one anomaly kind. The implementation reaches the model only
// through internal/harness. It only proposes: nothing it returns files a
// requirement or changes code.
type Noter interface {
	Note(ctx context.Context, kind string, facts []Fact) (string, error)
}

// Classify returns the anomaly kind of a record, or "" when it has none.
func Classify(f Fact) string {
	switch {
	case f.FirstCI == "fail":
		return KindCIFirstFail
	case f.Interventions > 0:
		return KindManual
	case f.Retries >= RetryAnomaly:
		return KindRetries
	}
	return ""
}

func (r *Recorder) day() string { return r.Clock.Now().In(r.loc()).Format("2006-01-02") }

// writeNotes looks at the records no note has been considered for. Each
// requirement is considered once: at most one note mentions it. Notes of one
// kind merge into the row of the day (the Noter is asked again with all of its
// requirements), and at most MaxNotesPerDay rows are created per day; what is
// over the cap, or meets the day's row of its kind already reported, waits for
// the next day.
func (r *Recorder) writeNotes(ctx context.Context) error {
	if r.Noter == nil {
		return nil
	}
	now := r.Clock.Now()
	if now.Before(r.nextNote) {
		return nil
	}
	pending, err := r.queryFacts(ctx, `WHERE noted = 0 ORDER BY finished_at, req_id`)
	if err != nil || len(pending) == 0 {
		return err
	}
	byKind := map[string][]Fact{}
	var kinds, clean []string
	for _, f := range pending {
		k := Classify(f)
		if k == "" {
			clean = append(clean, f.Req)
			continue
		}
		if _, ok := byKind[k]; !ok {
			kinds = append(kinds, k)
		}
		byKind[k] = append(byKind[k], f)
	}
	if err := r.markNoted(ctx, clean); err != nil {
		return err
	}
	for _, k := range kinds {
		if err := r.noteKind(ctx, r.day(), k, byKind[k]); err != nil {
			r.nextNote = now.Add(noteRetryAfter)
			r.logf("runrecord: note %s: %v", k, err)
			return nil // the requirements stay unnoted and are retried later
		}
	}
	return nil
}

// dayRow is the note of one kind on one day, if it exists.
type dayRow struct {
	exists   bool
	id       int64
	reported bool
	reqs     []string
}

func (r *Recorder) dayRow(ctx context.Context, day, kind string) (dayRow, error) {
	var row dayRow
	var reported int
	var reqsJSON string
	err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, reported, reqs FROM run_notes WHERE day = ? AND kind = ?`, day, kind).Scan(&row.id, &reported, &reqsJSON)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return row, nil
	}
	if err != nil {
		return row, err
	}
	row.exists, row.reported = true, reported == 1
	return row, json.Unmarshal([]byte(reqsJSON), &row.reqs)
}

// noteKind writes or merges the note of one kind and marks its requirements
// noted; it does nothing when the day has no room for them.
func (r *Recorder) noteKind(ctx context.Context, day, kind string, facts []Fact) error {
	row, err := r.dayRow(ctx, day, kind)
	if err != nil {
		return err
	}
	var all []Fact
	if row.exists {
		if row.reported {
			return nil // already in the digest; the rest goes in tomorrow's
		}
		if all, err = r.factsOf(ctx, row.reqs); err != nil {
			return err
		}
	} else {
		var n int
		if err := r.DB.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM run_notes WHERE day = ?`, day).Scan(&n)
		}); err != nil {
			return err
		}
		if n >= MaxNotesPerDay {
			return nil
		}
	}
	text, err := r.Noter.Note(ctx, kind, append(all, facts...))
	if err != nil {
		return err
	}
	if text = clip(strings.TrimSpace(text), maxNoteRunes); text == "" {
		return errors.New("the model returned no note")
	}
	return r.saveNote(ctx, day, kind, row, facts, text)
}

func (r *Recorder) factsOf(ctx context.Context, reqs []string) ([]Fact, error) {
	var all []Fact
	for _, q := range reqs {
		prev, err := r.queryFacts(ctx, `WHERE req_id = ?`, q)
		if err != nil {
			return nil, err
		}
		all = append(all, prev...)
	}
	return all, nil
}

func (r *Recorder) saveNote(ctx context.Context, day, kind string, row dayRow, facts []Fact, text string) error {
	reqs := row.reqs
	for _, f := range facts {
		reqs = append(reqs, f.Req)
	}
	b, err := json.Marshal(reqs)
	if err != nil {
		return err
	}
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		if row.exists {
			if _, err := tx.ExecContext(ctx, `UPDATE run_notes SET reqs = ?, note = ? WHERE id = ?`, string(b), text, row.id); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, `INSERT INTO run_notes (day, kind, reqs, note, created_at) VALUES (?, ?, ?, ?, ?)`,
			day, kind, string(b), text, r.Clock.Now().UTC().Format(timeLayout)); err != nil {
			return err
		}
		for _, f := range facts {
			if _, err := tx.ExecContext(ctx, `UPDATE run_records SET noted = 1 WHERE req_id = ?`, f.Req); err != nil {
				return err
			}
		}
		return nil
	})
}

func clip(s string, n int) string {
	if rs := []rune(s); len(rs) > n {
		return string(rs[:n]) + "…"
	}
	return s
}

func (r *Recorder) markNoted(ctx context.Context, reqs []string) error {
	if len(reqs) == 0 {
		return nil
	}
	return r.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, id := range reqs {
			if _, err := tx.ExecContext(ctx, `UPDATE run_records SET noted = 1 WHERE req_id = ?`, id); err != nil {
				return err
			}
		}
		return nil
	})
}

func (r *Recorder) queryFacts(ctx context.Context, where string, args ...any) ([]Fact, error) {
	var out []Fact
	err := r.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT req_id, outcome, total_seconds, retries, first_ci, interventions, cost_usd FROM run_records `+where, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var f Fact
			if err := rows.Scan(&f.Req, &f.Outcome, &f.TotalSeconds, &f.Retries, &f.FirstCI, &f.Interventions, &f.CostUSD); err != nil {
				return err
			}
			out = append(out, f)
		}
		return rows.Err()
	})
	return out, err
}
