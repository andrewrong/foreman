package history

import (
	"context"
	"time"
)

// Line is the latest reading of one resource.
type Line struct {
	Resource  string
	Remaining int64
	Limit     int64
	ResetsAt  time.Time // zero when unknown
}

// Snapshot is what `foreman status` shows of the shared resources (D-120 2).
type Snapshot struct {
	GitHub                        []Line // github/rest, github/graphql
	Models                        []Line // every model window; Limit is 100 (percent)
	RESTLastHour, GraphQLLastHour int64
	Alerts                        []string
}

// Snapshot reads the current levels, the last-hour GitHub calls and the alert
// lines of the last Tick.
func (w *Watcher) Snapshot(ctx context.Context) (Snapshot, error) {
	var s Snapshot
	line := func(res string) []Line {
		var out []Line
		for _, r := range w.Meters.WithPrefix(res) {
			out = append(out, Line{r.Resource, r.Remaining(), r.Capacity, r.ResetsAt})
		}
		return out
	}
	s.GitHub = append(line(ResGitHubREST), line(ResGitHubGraphQL)...)
	s.Models = line("model/")
	now := w.Clock.Now()
	var err error
	if s.RESTLastHour, err = w.Hist.LastHour(ctx, ResGitHubREST, now); err != nil {
		return s, err
	}
	if s.GraphQLLastHour, err = w.Hist.LastHour(ctx, ResGitHubGraphQL, now); err != nil {
		return s, err
	}
	s.Alerts = w.Alerts()
	return s, nil
}
