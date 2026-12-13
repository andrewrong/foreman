package app

import (
	"context"
	"slices"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/report/livetrack"
)

// deployReport is what a keeper's good deploy told foremand: the deployed
// commit and the commits it contains. It is the answer for the services that
// run exactly that commit (the mirror may not have fetched it yet).
type deployReport struct {
	commit  string
	history []string
}

// reconcile marks live the pending requirements of project (every project
// when empty) that the services' deployed versions carry (D-416). A
// requirement is carried when every service its change deploys runs a commit
// that contains its merge commit: the commit in rep when that is what the
// service runs, else git ancestry in the project's mirror. The live_commit is
// the version of the first such service.
func (a *App) reconcile(ctx context.Context, project string, rep *deployReport) ([]livetrack.Req, error) {
	carried := func(ctx context.Context, p livetrack.Pending) (string, bool, error) {
		first := ""
		for _, s := range a.neededServices(p) {
			dep := services.CurrentSHA(s)
			if dep == "" {
				return "", false, nil
			}
			in, err := a.runs(ctx, p, dep, rep)
			if err != nil || !in {
				return "", false, err
			}
			if first == "" {
				first = dep
			}
		}
		return first, first != "", nil
	}
	return a.live.Tracker.Reconcile(ctx, project, carried)
}

// neededServices are the services of the project's repo that the pending
// requirement's change deploys (all of them when its files are unknown).
func (a *App) neededServices(p livetrack.Pending) []*services.Service {
	svcs, _ := a.live.servicesOf(p.Project)
	if len(p.Files) == 0 {
		return svcs
	}
	var need []*services.Service
	for _, s := range svcs {
		if s.Affected(p.Files) {
			need = append(need, s)
		}
	}
	return need
}

// runs reports whether the commit dep, which a service runs, contains the
// requirement's merge commit: by the keeper's report when dep is the commit it
// just deployed, else by ancestry in the project's mirror.
func (a *App) runs(ctx context.Context, p livetrack.Pending, dep string, rep *deployReport) (bool, error) {
	if rep != nil && dep == rep.commit {
		return slices.Contains(rep.history, p.MergeSHA), nil
	}
	m := a.projectMirror(p.Project)
	if m == nil {
		return false, nil
	}
	return m.Contains(ctx, p.MergeSHA, dep)
}

// reconcileLive is the pass over every project's pending requirements against
// the versions the services run now. Foremand runs it every digest tick, so
// the first tick after a start backfills what a missed deploy report left
// pending; the keeper's report ends in the same reconcile (keeperLive).
func (a *App) reconcileLive(ctx context.Context, rep *deployReport) error {
	if a.live == nil {
		return nil
	}
	_, err := a.reconcile(ctx, "", rep)
	return err
}
