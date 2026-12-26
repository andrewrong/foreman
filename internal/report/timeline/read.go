package timeline

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/migrate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

type wire struct {
	Time, Event, Step, State, Reason, Detail string
	Kind, Cause, To, Trigger                 string
	OpenedAt                                 string `json:"opened_at"`
	CreatedAt                                string `json:"created_at"`
	StartedAt                                string `json:"started_at"`
	EndedAt                                  string `json:"ended_at"`
}

func ts(s string) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, s)
	return t
}

// ReadLog returns the records of the requirement in a foremand.jsonl stream:
// step transitions, wait causes, hold changes, acceptance, PR and CI times.
// Lines of other requirements and other events are skipped without parsing.
func ReadLog(r io.Reader, req string) ([]Rec, error) {
	needle := []byte(`"req":"` + req + `"`)
	var out []Rec
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), needle) {
			continue
		}
		var w wire
		if json.Unmarshal(sc.Bytes(), &w) != nil {
			continue
		}
		rec := Rec{At: ts(w.Time), Event: w.Event, Step: w.Step, Detail: w.Detail, Kind: w.Kind, Cause: w.Cause, Hold: w.To, Trigger: w.Trigger,
			Opened: ts(w.OpenedAt), Created: ts(w.CreatedAt), Started: ts(w.StartedAt), Ended: ts(w.EndedAt)}
		switch w.Event {
		case "hold_change", "wait_cause", "req_accepted", "pr_opened", "ci_timing":
		case "":
			continue
		default: // a step transition: the only record with a state
			if w.State == "" {
				continue
			}
			rec.State, rec.Reason = w.State, w.Reason
		}
		out = append(out, rec)
	}
	return out, sc.Err()
}

// Load reads the requirement from the home of the daemon: runs and pull
// request from work.db (read-only), records from logs/foremand*.jsonl (the
// rotated files too).
func Load(ctx context.Context, home, req string, now time.Time) (Input, error) {
	in := Input{Req: req, Now: now}
	db, err := sqlite.OpenReadOnly(filepath.Join(home, "db"), migrate.Work)
	if err != nil {
		return in, err
	}
	defer db.Close()
	if err := loadDB(ctx, db, &in); err != nil {
		return in, err
	}
	files, _ := filepath.Glob(filepath.Join(home, "logs", "foremand*.jsonl"))
	sort.Strings(files)
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			return in, err
		}
		recs, err := ReadLog(fh, req)
		fh.Close()
		if err != nil {
			return in, fmt.Errorf("timeline: reading %s: %w", filepath.Base(f), err)
		}
		in.Recs = append(in.Recs, recs...)
	}
	return in, nil
}

func loadDB(ctx context.Context, db *sqlite.DB, in *Input) error {
	return db.Read(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM requirements WHERE id = ?`, in.Req).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return fmt.Errorf("no requirement %s", in.Req)
		}
		var st sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT state FROM pull_requests WHERE req_id = ?`, in.Req).Scan(&st); err != nil && err != sql.ErrNoRows {
			return err
		}
		in.Merged = st.String == "merged"
		q, err := tx.QueryContext(ctx, `SELECT id, coalesce(step_id, ''), role, coalesce(started_at, ''), coalesce(ended_at, ''), coalesce(running_at, ''), coalesce(cmd_times, ''), json_extract(usage, '$.cost_usd') FROM runs WHERE req_id = ? ORDER BY started_at`, in.Req)
		if err != nil {
			return err
		}
		defer q.Close()
		for q.Next() {
			var id, step, role, a, b, c, ct string
			var cost sql.NullFloat64
			if err := q.Scan(&id, &step, &role, &a, &b, &c, &ct, &cost); err != nil {
				return err
			}
			r := Run{ID: id, Step: step, Role: role, Rec: model.ParseCmdRecord(ct), Cost: cost.Float64, Costed: cost.Valid}
			r.Start, _ = time.Parse(time.RFC3339Nano, a)
			r.End, _ = time.Parse(time.RFC3339Nano, b)
			r.Running, _ = time.Parse(time.RFC3339Nano, c)
			in.Runs = append(in.Runs, r)
		}
		if err := q.Err(); err != nil {
			return err
		}
		return loadHolds(ctx, tx, in)
	})
}

// Text is the whole command: load, build, render.
func Text(ctx context.Context, home, req string, now time.Time, loc *time.Location) (string, error) {
	in, err := Load(ctx, home, req, now)
	if err != nil {
		return "", err
	}
	return strings.TrimRight(Render(Build(in), loc), "\n") + "\n", nil
}
