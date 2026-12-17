// Package mirror copies the pull requests of every served project's repository
// into work.db so the web console reads a cache and never GitHub (D-494).
package mirror

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	// Interval is the fixed time between two looks at one repository.
	Interval = 5 * time.Minute
	// FullEvery bounds how stale a repository's rows get when the change
	// detector keeps answering "unchanged" (it cannot see a CI run finish).
	FullEvery = time.Hour
	// Retain is how long a merged or closed PR stays in the cache.
	Retain = 90 * 24 * time.Hour
)

// Source is the part of forge ops the mirror calls.
type Source interface {
	PRRecentChanged(ctx context.Context, call ops.Call, r ops.Repo) (bool, error)
	PRMirror(ctx context.Context, call ops.Call, r ops.Repo) (ops.MirrorResult, error)
}

// Target is one repository to mirror for a project.
type Target struct {
	Project string
	Repo    ops.Repo
}

// Mirror syncs targets into DB (work.db).
type Mirror struct {
	DB    *sqlite.DB
	Ops   Source
	Clock clock.Clock
	// Force reads every target now, whatever its schedule says, and reads it in
	// full (D-506). A rate-limit backoff still holds.
	Force bool
}

type state struct{ try, ok, full, errText, backoff string }

// Sync looks at each target that is due. One repository failing is recorded on
// its own gh_sync row and does not stop the next.
func (m *Mirror) Sync(ctx context.Context, targets []Target) {
	for _, t := range targets {
		if ctx.Err() != nil {
			return
		}
		m.syncOne(ctx, t)
	}
}

func (m *Mirror) syncOne(ctx context.Context, t Target) {
	now := m.Clock.Now().UTC()
	repo := t.Repo.String()
	s, pending, err := m.load(ctx, repo)
	if err != nil || (m.Force && inBackoff(now, s)) || (!m.Force && !due(now, s)) {
		return
	}
	s.try = stamp(now)
	call := ops.Call{Priority: gate.P3, Caller: gate.Caller{Project: t.Project, Role: "mirror"}}
	full := m.Force || s.ok == "" || s.full == "" || pending || now.Sub(parse(s.full)) >= FullEvery
	if !full {
		changed, err := m.Ops.PRRecentChanged(ctx, call, t.Repo)
		if err != nil {
			m.fail(ctx, t, s, err)
			return
		}
		full = changed
	}
	if !full {
		s.ok, s.errText, s.backoff = s.try, "", ""
		m.save(ctx, t, s)
		return
	}
	res, err := m.Ops.PRMirror(ctx, call, t.Repo)
	if err != nil {
		m.fail(ctx, t, s, err)
		return
	}
	s.ok, s.full, s.errText, s.backoff = s.try, s.try, "", ""
	if res.Limit > 0 && res.Remaining*5 < res.Limit && !res.ResetAt.IsZero() {
		s.backoff = stamp(res.ResetAt)
	}
	if err := m.store(ctx, t, res.PRs, now); err != nil {
		s.errText = err.Error()
		s.ok = ""
	}
	m.save(ctx, t, s)
}

func inBackoff(now time.Time, s state) bool { return s.backoff != "" && now.Before(parse(s.backoff)) }

// due reports whether the repository may be asked now.
func due(now time.Time, s state) bool {
	if inBackoff(now, s) {
		return false
	}
	return s.try == "" || now.Sub(parse(s.try)) >= Interval
}

// fail records an error; a rate limit also sets the backoff to its reset.
func (m *Mirror) fail(ctx context.Context, t Target, s state, cause error) {
	s.errText = cause.Error()
	now := m.Clock.Now().UTC()
	var rl client.RateLimited
	var sl client.SecondaryLimited
	switch {
	case errors.As(cause, &rl) && !rl.Reset.IsZero():
		s.backoff = stamp(rl.Reset)
	case errors.As(cause, &sl):
		s.backoff = stamp(now.Add(sl.RetryAfter))
	}
	m.save(ctx, t, s)
}

func (m *Mirror) load(ctx context.Context, repo string) (state, bool, error) {
	var s state
	var pending bool
	err := m.DB.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRow(`SELECT last_try_at, last_ok_at, last_full_at, last_error, backoff_until FROM gh_sync WHERE repo = ?`, repo).
			Scan(&s.try, &s.ok, &s.full, &s.errText, &s.backoff)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		return tx.QueryRow(`SELECT EXISTS (SELECT 1 FROM gh_pulls WHERE repo = ? AND state = 'open' AND ci = 'pending')`, repo).Scan(&pending)
	})
	return s, pending, err
}

func (m *Mirror) save(ctx context.Context, t Target, s state) {
	_ = m.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO gh_sync (repo, project, last_try_at, last_ok_at, last_full_at, last_error, backoff_until)
VALUES (?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(repo) DO UPDATE SET project = excluded.project, last_try_at = excluded.last_try_at, last_ok_at = excluded.last_ok_at,
 last_full_at = excluded.last_full_at, last_error = excluded.last_error, backoff_until = excluded.backoff_until`,
			t.Repo.String(), t.Project, s.try, s.ok, s.full, s.errText, s.backoff)
		return err
	})
}

// store upserts the read PRs (a row is rewritten only when something the page
// shows changed, so synced_at says when it last did) and drops old closed ones.
func (m *Mirror) store(ctx context.Context, t Target, prs []ops.MirrorPR, now time.Time) error {
	return m.DB.Write(ctx, func(tx *sql.Tx) error {
		for _, p := range prs {
			_, err := tx.Exec(`INSERT INTO gh_pulls (repo, project, number, title, url, author, state, draft, head_branch, head_sha,
 base_branch, ci, review, created_at, updated_at, merged_at, closed_at, synced_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(repo, number) DO UPDATE SET project = excluded.project, title = excluded.title, url = excluded.url,
 author = excluded.author, state = excluded.state, draft = excluded.draft, head_branch = excluded.head_branch,
 head_sha = excluded.head_sha, base_branch = excluded.base_branch, ci = excluded.ci, review = excluded.review,
 created_at = excluded.created_at, updated_at = excluded.updated_at, merged_at = excluded.merged_at,
 closed_at = excluded.closed_at, synced_at = excluded.synced_at
WHERE gh_pulls.updated_at <> excluded.updated_at OR gh_pulls.ci <> excluded.ci OR gh_pulls.review <> excluded.review
 OR gh_pulls.state <> excluded.state OR gh_pulls.draft <> excluded.draft OR gh_pulls.title <> excluded.title
 OR gh_pulls.head_sha <> excluded.head_sha`,
				t.Repo.String(), t.Project, p.Number, p.Title, p.URL, p.Author, p.State, p.Draft, p.HeadBranch, p.HeadSHA,
				p.BaseBranch, p.CI, p.Review, p.CreatedAt, p.UpdatedAt, p.MergedAt, p.ClosedAt, stamp(now))
			if err != nil {
				return err
			}
		}
		_, err := tx.Exec(`DELETE FROM gh_pulls WHERE repo = ? AND state <> 'open' AND updated_at < ?`,
			t.Repo.String(), stamp(now.Add(-Retain)))
		return err
	})
}

func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func parse(s string) time.Time {
	t, _ := time.Parse(time.RFC3339, s)
	return t
}
