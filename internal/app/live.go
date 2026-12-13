package app

import (
	"context"
	"path/filepath"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// liveRun is the "merged, not yet live" tracking of D-331: the req_live
// tracker, the project each GitHub repo belongs to, and the two thresholds
// (notify.live_alarm_after, notify.stuck_after).
type liveRun struct {
	Tracker *livetrack.Tracker
	Repos   map[string]string // owner/name -> project
	Runner  *livetrack.Runner // set with the digest, when notification is on
	Alarm   time.Duration
	Stuck   time.Duration
	Idle    time.Duration // notify.idle_after (D-362)
}

// newLiveRun builds the tracker of cfg over the work store. Whether a project
// has a managed service and which of its paths deploy it come from the
// keeper's services.toml, read at the time of the question (it is the file the
// keeper reads too).
func newLiveRun(cfg Config, st *sqlite.Stores) *liveRun {
	l := &liveRun{Repos: map[string]string{}, Alarm: cfg.Notify.LiveAlarmAfter.D(), Stuck: cfg.Notify.StuckAfter.D(), Idle: cfg.Notify.IdleAfter.D()}
	repoOf := map[string]string{}
	for _, p := range cfg.projectConfigs() {
		repo := p.Repo.String()
		l.Repos[repo] = p.Name
		repoOf[p.Name] = repo
	}
	// repoServices are the services that deploy the repo of a project; ok is
	// false when the file cannot be read, and the alarm side is taken (D-415:
	// a repo may run several services, and a change that deploys any of them
	// is not live until that one is deployed).
	repoServices := func(project string) (svcs []*services.Service, ok bool) {
		all, err := services.Load(cfg.Home, filepath.Join(cfg.Home, "config", "services.toml"))
		if err != nil {
			return nil, false
		}
		for _, s := range all {
			if s.Repo == repoOf[project] {
				svcs = append(svcs, s)
			}
		}
		return svcs, true
	}
	l.Tracker = &livetrack.Tracker{DB: st.Work, Clock: cfg.Clock,
		NoDeploy: func(project string) []string { return cfg.LiveNoDeploy[project] },
		Served: func(project string) bool {
			svcs, ok := repoServices(project)
			return !ok || len(svcs) > 0 // unreadable: assume served, the alarm is the safe side
		},
		Affected: func(project string, files []string) bool {
			svcs, ok := repoServices(project)
			if !ok || len(svcs) == 0 {
				return true
			}
			for _, s := range svcs {
				if s.Affected(files) {
					return true
				}
			}
			return false
		}}
	return l
}

// liveNoDeploy is live.no_deploy_paths of every project.
func liveNoDeploy(eff *schema.Effective) map[string][]string {
	out := map[string][]string{}
	for n, p := range eff.Projects {
		out[n] = p.Live.NoDeployPaths
	}
	return out
}

// keeperLive is KeeperHooks.Live: a good deploy of commit marks the merged
// requirements it contains live and answers their titles. A repo that is not a
// project, or no tracking, answers nothing.
func (a *App) keeperLive(ctx context.Context, repo, commit string, history []string) ([]string, error) {
	if a.live == nil {
		return nil, nil
	}
	project, ok := a.live.Repos[repo]
	if !ok {
		return nil, nil
	}
	reqs, err := a.live.Tracker.MarkLive(ctx, project, commit, history)
	titles := make([]string, 0, len(reqs))
	for _, r := range reqs {
		titles = append(titles, r.Title)
	}
	return titles, err
}
