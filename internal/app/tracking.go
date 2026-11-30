package app

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/digest"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// TrackedConfig is one tracking-only project (tracking_only, D-124 ②).
type TrackedConfig struct {
	Name, Remote, Branch string
}

// Tracked is the wired side of a tracking-only project: only its mirror. No
// integration directory, sandbox, health check or stage is built, and the
// scheduler does not know the project, so nothing is ever dispatched or merged.
type Tracked struct {
	Name, Branch string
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
			m, err = session.CloneMirror(ctx, a.Git, dir, tc.Remote)
		}
		if err != nil {
			return fmt.Errorf("tracked project %s: %w", tc.Name, err)
		}
		if cfg.GitHubToken != "" {
			if err := m.UseToken(cfg.GitHubToken); err != nil {
				return fmt.Errorf("tracked project %s: %w", tc.Name, err)
			}
		}
		a.Tracked = append(a.Tracked, &Tracked{Name: tc.Name, Branch: tc.Branch, Mirror: m})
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

// trailers is digest.Digester.Trailers: the requirements of a tracking-only
// project that carry a Req trailer on its tracked branch. The mirror is
// fetched first; when the fetch fails the last fetched state is read.
func (a *App) trailers(logf func(string, ...any)) func(context.Context, string) ([]digest.Merged, error) {
	return func(ctx context.Context, project string) ([]digest.Merged, error) {
		i := slices.IndexFunc(a.Tracked, func(t *Tracked) bool { return t.Name == project })
		if i < 0 {
			return nil, fmt.Errorf("project %s is not tracked", project)
		}
		t := a.Tracked[i]
		if err := t.Mirror.Update(ctx); err != nil && logf != nil {
			logf("tracked project %s: fetch failed, reading the last fetched state: %v", project, err)
		}
		return readTrailers(ctx, t)
	}
}

func readTrailers(ctx context.Context, t *Tracked) ([]digest.Merged, error) {
	commits, err := t.Mirror.TrailerCommits(ctx, t.Branch, "Req", trailerScanLimit)
	if err != nil {
		return nil, err
	}
	var out []digest.Merged
	for _, c := range commits {
		for _, v := range c.Values {
			if id := strings.TrimSpace(v); model.ProjectOf(id) == t.Name {
				out = append(out, digest.Merged{ReqID: id, At: c.At})
			}
		}
	}
	return out, nil
}
