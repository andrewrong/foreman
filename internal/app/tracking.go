package app

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// TrackedConfig is one tracking-only project (tracking_only, D-124 ②).
type TrackedConfig struct {
	Name, Remote, Branch string
	Repo                 ops.Repo
}

// Tracked is the wired side of a tracking-only project: only its mirror. No
// integration directory, sandbox, health check or stage is built, and the
// scheduler does not know the project, so nothing is ever dispatched or merged.
type Tracked struct {
	Name, Branch string
	Repo         ops.Repo
	Mirror       *session.Mirror
}

// trailerScanLimit is how many of the newest commits of a tracked branch are
// read for Req trailers.
const trailerScanLimit = 2000

func (a *App) wireTracked(ctx context.Context, cfg Config) error {
	for _, tc := range cfg.Tracked {
		dir := session.MirrorDir(cfg.Home, tc.Name)
		var m *session.Mirror
		var err error
		if _, serr := os.Stat(dir); serr == nil {
			m, err = openMirror(ctx, a.Git, dir, tc.Remote)
		} else {
			m, err = session.CloneMirrorWithToken(ctx, a.Git, dir, tc.Remote, cfg.GitHubToken)
		}
		if err == nil && cfg.GitHubToken != "" {
			err = m.UseToken(cfg.GitHubToken)
		}
		if err != nil {
			a.skipProject(cfg, tc.Name, err) // D-306
			continue
		}
		m.UseClockEvery(cfg.Clock, TrackedSyncEvery) // fetch time for the tool page (D-560)
		a.Tracked = append(a.Tracked, &Tracked{Name: tc.Name, Branch: tc.Branch, Repo: tc.Repo, Mirror: m})
	}
	return nil
}

// TrackingProjects is server.Source.Tracking.
func (a *App) TrackingProjects() []string {
	var out []string
	for _, t := range a.Tracked {
		out = append(out, t.Name)
	}
	return out
}

// AddRequirement is server.Source.ReqAdd: `foreman req add <project> "<title>"`
// (D-124 ②). Only a tracking-only project takes it; the row is made by
// internal/pipeline/state (C-01).
func (a *App) AddRequirement(ctx context.Context, project, title string) (string, error) {
	if !slices.Contains(a.TrackingProjects(), project) {
		return "", fmt.Errorf("项目 %q 不是只跟踪项目（tracking_only），不能用 req add 创建需求", project)
	}
	id, err := state.AddTrackedRequirement(ctx, a.Stores.Work, project, title)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("已创建 %s；提交信息里加一行 Req: %s", id, id), nil
}

// TrackedSyncEvery is the period of the tracked-branch scan (D-125).
const TrackedSyncEvery = time.Hour

// SyncTracked fetches each tracking-only project's mirror and records, in
// tracked_done, every existing requirement that has a Req trailer on the
// tracked branch (D-125). It runs at startup and then once per
// TrackedSyncEvery on the injected clock; calls in between do nothing. A
// failing project is logged (no commit content) and retried next period.
func (a *App) SyncTracked(ctx context.Context, clk clock.Clock, logf func(string, ...any)) {
	now := clk.Now()
	if !a.lastTrackedSync.IsZero() && now.Sub(a.lastTrackedSync) < TrackedSyncEvery {
		return
	}
	a.lastTrackedSync = now
	for _, t := range a.Tracked {
		if err := t.Mirror.Update(ctx); err != nil && logf != nil {
			logf("tracked project %s: fetch failed, reading the last fetched state: %v", t.Name, err)
		}
		if err := a.recordTrailers(ctx, t); err != nil && logf != nil {
			logf("tracked project %s: reading the tracked branch failed: %v", t.Name, err)
		}
	}
}

// recordTrailers upserts a tracked_done row for each requirement of t's
// project named by a Req trailer; ids without a requirement are ignored.
func (a *App) recordTrailers(ctx context.Context, t *Tracked) error {
	commits, err := t.Mirror.TrailerCommits(ctx, t.Branch, "Req", trailerScanLimit)
	if err != nil {
		return err
	}
	return a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		// oldest commit first, so the earliest commit naming a requirement wins
		for i := len(commits) - 1; i >= 0; i-- {
			c := commits[i]
			for _, v := range c.Values {
				id := strings.TrimSpace(v)
				if model.ProjectOf(id) != t.Name {
					continue
				}
				if _, err := tx.ExecContext(ctx, `INSERT INTO tracked_done (req_id, sha, committed_at)
					SELECT id, ?, ? FROM requirements WHERE id = ?
					ON CONFLICT (req_id) DO NOTHING`, c.SHA, c.At.UTC().Format(trackedTimeLayout), id); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// trackedTimeLayout is the layout of the work.db time columns.
const trackedTimeLayout = "2006-01-02T15:04:05.000000000Z07:00"
