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

	home   string
	repoOf map[string]string // project -> owner/name
}

// servicesOf is the one place a project is tied to its services (D-416): by
// the GitHub repo (the project's github_repo and the service's repo), never by
// name, so project math-trainer and service math_trainer belong together. ok
// is false when services.toml cannot be read. A repo may run several services
// (D-415): a change that deploys any of them is not live until that one is.
func (l *liveRun) servicesOf(project string) (svcs []*services.Service, ok bool) {
	all, err := services.Load(l.home, filepath.Join(l.home, "config", "services.toml"))
	return services.ForRepo(all, l.repoOf[project]), err == nil
}

// newLiveRun builds the tracker of cfg over the work store. Whether a project
// has a managed service and which of its paths deploy it come from the
// keeper's services.toml, read at the time of the question (it is the file the
// keeper reads too).
func newLiveRun(cfg Config, st *sqlite.Stores) *liveRun {
	l := &liveRun{Repos: map[string]string{}, repoOf: map[string]string{}, Alarm: cfg.Notify.LiveAlarmAfter.D(), Stuck: cfg.Notify.StuckAfter.D(), Idle: cfg.Notify.IdleAfter.D()}
	l.home = cfg.Home
	for _, p := range cfg.projectConfigs() {
		repo := p.Repo.String()
		l.Repos[repo] = p.Name
		l.repoOf[p.Name] = repo
	}
	l.Tracker = &livetrack.Tracker{DB: st.Work, Clock: cfg.Clock,
		NoDeploy: func(project string) []string { return cfg.LiveNoDeploy[project] },
		Served: func(project string) bool {
			svcs, ok := l.servicesOf(project)
			return !ok || len(svcs) > 0 // unreadable: assume served, the alarm is the safe side
		},
		Affected: func(project string, files []string) bool {
			svcs, ok := l.servicesOf(project)
			return !ok || len(svcs) == 0 || services.AnyAffected(svcs, files)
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
	reqs, err := a.reconcile(ctx, project, &deployReport{commit: commit, history: history})
	titles := make([]string, 0, len(reqs))
	for _, r := range reqs {
		titles = append(titles, r.Title)
	}
	return titles, err
}
