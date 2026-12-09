// Package livetrack tracks a merged requirement until it is live (D-331): the
// commit that merged it runs in the managed service. It reads and writes only
// work.db (the req_live table); the keeper's deploy report, the path rules and
// the question "does this project have a service" are handed in. It never
// calls a model: whether a merge needs a deploy is decided by path rules.
package livetrack

import (
	"context"
	"database/sql"
	"encoding/json"
	"path"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// timeLayout is the layout of the time columns (the writers use the same).
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// DefaultNoDeploy returns the paths whose change alone never needs a deploy: tests
// and documents. A pattern ending in "/" is a directory at any depth, any
// other pattern is matched against the file's base name (path.Match).
func DefaultNoDeploy() []string {
	return []string{"docs/", "doc/", "test/", "tests/", "testdata/", "*.md", "*_test.go", "*_test.py", "test_*.py", "*.test.ts", "*.spec.ts"}
}

// Req is one tracked requirement.
type Req struct {
	ID, Project, Title string
	MergedAt           time.Time
}

// Tracker is the req_live store.
type Tracker struct {
	DB    *sqlite.DB
	Clock clock.Clock
	// NoDeploy returns the project's no-deploy path patterns; nil, or an empty
	// result, means DefaultNoDeploy.
	NoDeploy func(project string) []string
	// Served reports whether the project has a managed service; nil means yes.
	// A project without one is complete at merge.
	Served func(project string) bool
	// Affected reports whether a change of files deploys the project's
	// service; nil means every change does. A merge it refuses is never
	// deployed by the keeper, so it is complete at merge like a test-only one.
	Affected func(project string, files []string) bool
}

func (t *Tracker) now() string { return t.Clock.Now().UTC().Format(timeLayout) }

// Classify completes, at merge, the pending requirements that need no deploy:
// the project has no service, or every changed path is a test or document
// path. A merge whose files are unknown is never classified.
func (t *Tracker) Classify(ctx context.Context) error {
	type row struct {
		id, project, files string
	}
	var pending []row
	err := t.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT req_id, project, files FROM req_live WHERE state = 'pending'`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var r row
			if err := rs.Scan(&r.id, &r.project, &r.files); err != nil {
				return err
			}
			pending = append(pending, r)
		}
		return rs.Err()
	})
	if err != nil || len(pending) == 0 {
		return err
	}
	return t.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, r := range pending {
			how := ""
			var files []string
			_ = json.Unmarshal([]byte(r.files), &files)
			switch {
			case t.Served != nil && !t.Served(r.project):
				how = "no_service"
			case onlyNoDeploy(files, t.patterns(r.project)),
				len(files) > 0 && t.Affected != nil && !t.Affected(r.project, files):
				how = "no_deploy"
			}
			if how == "" {
				continue
			}
			if _, err := tx.ExecContext(ctx, `UPDATE req_live SET state = 'live', how = ?, live_at = merged_at WHERE req_id = ? AND state = 'pending'`, how, r.id); err != nil {
				return err
			}
			if err := queueLive(ctx, tx, r.id, "", t.now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func (t *Tracker) patterns(project string) []string {
	if t.NoDeploy != nil {
		if p := t.NoDeploy(project); len(p) > 0 {
			return p
		}
	}
	return DefaultNoDeploy()
}

func onlyNoDeploy(files, patterns []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, f := range files {
		if !matchAny(f, patterns) {
			return false
		}
	}
	return true
}

func matchAny(file string, patterns []string) bool {
	for _, p := range patterns {
		if dir, ok := strings.CutSuffix(p, "/"); ok {
			if strings.HasPrefix(file, dir+"/") || strings.Contains(file, "/"+dir+"/") {
				return true
			}
			continue
		}
		if ok, _ := path.Match(p, path.Base(file)); ok {
			return true
		}
	}
	return false
}

// MarkLive marks the pending requirements of project whose merge commit is in
// history (the commits the deployed commit contains) as live at commit, and
// returns them. The requirements that need no deploy are completed first, so
// they are not reported as made live by this deploy.
func (t *Tracker) MarkLive(ctx context.Context, project, commit string, history []string) ([]Req, error) {
	if err := t.Classify(ctx); err != nil {
		return nil, err
	}
	in := make(map[string]bool, len(history))
	for _, h := range history {
		in[h] = true
	}
	var hit []Req
	err := t.DB.Write(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT l.req_id, l.merged_at, l.merge_sha, COALESCE(json_extract(r.spec, '$.title'), '')
			FROM req_live l JOIN requirements r ON r.id = l.req_id WHERE l.state = 'pending' AND l.project = ? ORDER BY l.merged_at, l.req_id`, project)
		if err != nil {
			return err
		}
		for rs.Next() {
			q := Req{Project: project}
			var at, s string
			if err := rs.Scan(&q.ID, &at, &s, &q.Title); err != nil {
				_ = rs.Close()
				return err
			}
			q.MergedAt, _ = time.Parse(timeLayout, at)
			if s != "" && in[s] {
				hit = append(hit, q)
			}
		}
		if err := rs.Close(); err != nil {
			return err
		}
		for _, q := range hit {
			if _, err := tx.ExecContext(ctx, `UPDATE req_live SET state = 'live', how = 'deploy', live_at = ?, live_commit = ? WHERE req_id = ?`, t.now(), commit, q.ID); err != nil {
				return err
			}
			if err := queueLive(ctx, tx, q.ID, commit, t.now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return hit, nil
}

// list reads req_live rows with a WHERE clause over alias l.
func (t *Tracker) list(ctx context.Context, where string, args ...any) ([]Req, error) {
	var out []Req
	err := t.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT l.req_id, l.project, l.merged_at, COALESCE(json_extract(r.spec, '$.title'), '')
			FROM req_live l JOIN requirements r ON r.id = l.req_id WHERE `+where+` ORDER BY l.merged_at, l.req_id`, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var q Req
			var at string
			if err := rs.Scan(&q.ID, &q.Project, &at, &q.Title); err != nil {
				return err
			}
			q.MergedAt, _ = time.Parse(timeLayout, at)
			out = append(out, q)
		}
		return rs.Err()
	})
	return out, err
}

// Unlive lists the merged requirements that are not live yet.
func (t *Tracker) Unlive(ctx context.Context) ([]Req, error) {
	if err := t.Classify(ctx); err != nil {
		return nil, err
	}
	return t.list(ctx, `l.state = 'pending'`)
}

// Overdue lists the pending requirements merged more than after ago that no
// alarm has covered yet.
func (t *Tracker) Overdue(ctx context.Context, after time.Duration) ([]Req, error) {
	if err := t.Classify(ctx); err != nil {
		return nil, err
	}
	return t.list(ctx, `l.state = 'pending' AND l.alarmed_at IS NULL AND l.merged_at <= ?`, t.Clock.Now().Add(-after).UTC().Format(timeLayout))
}

// MarkAlarmed records that the alarm covered rs: they are not alarmed again.
func (t *Tracker) MarkAlarmed(ctx context.Context, rs []Req) error {
	return t.mark(ctx, `UPDATE req_live SET alarmed_at = ? WHERE req_id = ?`, rs)
}

// Recovered lists the alarmed requirements that are live now and whose
// "now live" notice has not gone out.
func (t *Tracker) Recovered(ctx context.Context) ([]Req, error) {
	return t.list(ctx, `l.state = 'live' AND l.alarmed_at IS NOT NULL AND l.recovered_at IS NULL`)
}

// MarkRecovered records that the "now live" notice covered rs.
func (t *Tracker) MarkRecovered(ctx context.Context, rs []Req) error {
	return t.mark(ctx, `UPDATE req_live SET recovered_at = ? WHERE req_id = ?`, rs)
}

func (t *Tracker) mark(ctx context.Context, stmt string, rs []Req) error {
	if len(rs) == 0 {
		return nil
	}
	return t.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, q := range rs {
			if _, err := tx.ExecContext(ctx, stmt, t.now(), q.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// LiveBetween lists the requirements that went live in [from, to).
func (t *Tracker) LiveBetween(ctx context.Context, from, to time.Time) ([]Req, error) {
	if err := t.Classify(ctx); err != nil {
		return nil, err
	}
	return t.list(ctx, `l.state = 'live' AND l.live_at >= ? AND l.live_at < ?`, from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
}
