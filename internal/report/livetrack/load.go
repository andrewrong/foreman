package livetrack

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// openWindow is how long after its merge a done requirement is still checked
// for the open list (an unproven item is worth saying for a month).
const openWindow = 30 * 24 * time.Hour

// Load reads the facts of one requirement from work.db and judges them.
func Load(ctx context.Context, db *sqlite.DB, id string) (Verdict, error) {
	var f Facts
	err := db.Read(ctx, func(tx *sql.Tx) error {
		var err error
		f, err = loadFacts(ctx, tx, id)
		return err
	})
	if err != nil {
		return Verdict{}, err
	}
	return Judge(f), nil
}

func parseTime(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

func loadFacts(ctx context.Context, tx *sql.Tx, id string) (Facts, error) {
	f := Facts{ID: id}
	var spec, state, entered, reason, from, fault string
	err := tx.QueryRowContext(ctx, `SELECT spec, COALESCE(json_extract(bp, '$.state'), 'drafted'), COALESCE(json_extract(bp, '$.entered_at'), ''),
		COALESCE(json_extract(bp, '$.dropped_reason'), json_extract(bp, '$.reason'), ''), COALESCE(json_extract(bp, '$.handoff_from'), ''),
		COALESCE(json_extract(bp, '$.fault'), ''), COALESCE(json_extract(bp, '$.wait_cause'), '')
		FROM requirements WHERE id = ?`, id).Scan(&spec, &state, &entered, &reason, &from, &fault, &f.WaitCause)
	if err == sql.ErrNoRows {
		return f, fmt.Errorf("requirement %s not found", id)
	}
	if err != nil {
		return f, err
	}
	var s model.Spec
	_ = json.Unmarshal([]byte(spec), &s)
	f.Title, f.Goal, f.State, f.Since, f.Reason = s.Title, s.Goal, state, parseTime(entered), reason
	f.Fault = fault != ""
	for _, a := range s.Outcome {
		f.Items = append(f.Items, Item{ID: a.ID, Verify: string(a.Verify), Detail: a.VerifyDetail})
	}
	f.PR = prOf(ctx, tx, id)
	var mergedAt, files, live, liveAt, liveCommit sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT merged_at, merge_sha, files, state, live_at, live_commit FROM req_live WHERE req_id = ?`, id).
		Scan(&mergedAt, &f.MergeSHA, &files, &live, &liveAt, &liveCommit)
	switch {
	case err == nil:
		f.Merged, f.MergedAt = true, parseTime(mergedAt.String)
		f.Live, f.LiveAt, f.LiveCommit = live.String == "live", parseTime(liveAt.String), liveCommit.String
		_ = json.Unmarshal([]byte(files.String), &f.Files)
	case err == sql.ErrNoRows:
		f.Merged, f.Live = state == "done", state == "done" // a legacy done row has no live row: nothing to wait for
	default:
		return f, err
	}
	if f.Since.IsZero() && f.Merged {
		f.Since = f.MergedAt
	}
	var sub, note sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT MIN(started_at) FROM runs WHERE req_id = ?`, id).Scan(&sub); err != nil {
		return f, err
	}
	f.Submitted = parseTime(sub.String)
	err = tx.QueryRowContext(ctx, `SELECT note FROM runs WHERE req_id = ? AND role = 'check' AND outcome = 'ok' ORDER BY ended_at DESC, id DESC LIMIT 1`, id).Scan(&note)
	if err != nil && err != sql.ErrNoRows {
		return f, err
	}
	f.CheckNote = note.String
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM runs WHERE req_id = ? AND role = 'reviewer' AND outcome = 'ok')`, id).Scan(&f.ReviewOK); err != nil {
		return f, err
	}
	if f.State == "handed_off" || strings.HasPrefix(f.State, "hold_") {
		if f.Reason == "" {
			f.Reason = lastFailure(ctx, tx, id)
		}
		if from != "" {
			f.Reason = strings.TrimSpace(from + " " + f.Reason)
		}
	}
	return f, nil
}

// prOf is the pull request number of a requirement, 0 when it has none.
func prOf(ctx context.Context, tx *sql.Tx, id string) int {
	var n sql.NullInt64
	_ = tx.QueryRowContext(ctx, `SELECT number FROM pull_requests WHERE req_id = ?`, id).Scan(&n)
	return int(n.Int64)
}

// lastFailure is the first line of the note of the newest run that did not end ok.
func lastFailure(ctx context.Context, tx *sql.Tx, id string) string {
	var note sql.NullString
	_ = tx.QueryRowContext(ctx, `SELECT note FROM runs WHERE req_id = ? AND status = 'ended' AND outcome <> 'ok' AND note IS NOT NULL
		ORDER BY ended_at DESC, id DESC LIMIT 1`, id).Scan(&note)
	line, _, _ := strings.Cut(strings.TrimSpace(note.String), "\n")
	if r := []rune(line); len(r) > 80 {
		line = string(r[:80]) + "…"
	}
	return line
}

// Open judges every requirement that is not in a terminal verdict: the blueprint
// requirements still going, and those merged within openWindow that are not done
// (merged_unproven, merged and not yet live). Oldest first.
func Open(ctx context.Context, db *sqlite.DB, now time.Time) ([]Verdict, error) {
	var out []Verdict
	err := db.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT id FROM requirements WHERE flow = 'blueprint' AND status = 'submitted'
			AND (COALESCE(json_extract(bp, '$.state'), 'drafted') NOT IN ('done', 'dropped', 'rejected')
			     OR id IN (SELECT req_id FROM req_live WHERE merged_at > ?)) ORDER BY id`, now.Add(-openWindow).UTC().Format(timeLayout))
		if err != nil {
			return err
		}
		var ids []string
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				_ = rs.Close()
				return err
			}
			ids = append(ids, id)
		}
		if err := rs.Close(); err != nil {
			return err
		}
		for _, id := range ids {
			f, err := loadFacts(ctx, tx, id)
			if err != nil {
				return err
			}
			if v := Judge(f); !v.Terminal() {
				out = append(out, v)
			}
		}
		return nil
	})
	return out, err
}
