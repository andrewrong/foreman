package peek

import (
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

// Docker-way services have no pid.json: their health is the keeper's container
// watch (run/docker-watch.json, D-472), read here with the fields the keeper
// writes (supervise.DockerState).
const (
	WayDocker = "docker"

	watchRunning   = "running"
	watchStopped   = "stopped"
	watchUnhealthy = "unhealthy"
)

// HistoryWindow is how far back the health history reaches (the keeper keeps
// no more).
const HistoryWindow = healthlog.Window

type dockerFile struct {
	State  string `json:"state"`
	Since  string `json:"since"`
	Detail string `json:"detail"`
}

// dockerRecord reads the watch record. have is false when there is no usable
// one: missing, unreadable, or the empty state an owner stop leaves.
func dockerRecord(run string) (rec dockerFile, have bool) {
	if readJSON(filepath.Join(run, "docker-watch.json"), &rec) != "present" || rec.State == "" {
		return dockerFile{}, false
	}
	return rec, true
}

// dockerVerdict sets status, since and detail of a docker-way service from the
// watch record. The keeper writes the record, so without a running keeper it
// proves nothing; a record that says "unknown" (docker did not answer) is
// unknown, never healthy.
func dockerVerdict(s *Service, rec dockerFile, have, stopped bool, keeper string) {
	switch {
	case stopped:
		s.Status = Stopped
		return
	case !have || keeper != KeeperRunning:
		s.Status = Unknown
		return
	}
	switch rec.State {
	case watchRunning:
		s.Status, s.Since = OK, rfc(rec.Since)
		if len(s.Problems) > 0 || s.Unavailable != nil {
			s.Status, s.Since = Problem, earliest(s)
		}
	case watchStopped:
		s.Status, s.Since, s.Detail = Down, rfc(rec.Since), rec.Detail
	case watchUnhealthy:
		s.Status, s.Since, s.Detail = Problem, rfc(rec.Since), rec.Detail
	default:
		s.Status, s.Detail = Unknown, rec.Detail
	}
}

// earliest is the start of the oldest open problem, or of the outage.
func earliest(s *Service) string {
	var out string
	for _, p := range s.Problems {
		if out == "" || p.Since < out {
			out = p.Since
		}
	}
	if out == "" && s.Unavailable != nil {
		out = s.Unavailable.Since
	}
	return out
}

// Episode is one stretch of bad health of one source: from the event that
// began it to the one that ended it, or ongoing (Ended empty).
type Episode struct {
	Source  string `json:"source"`
	Started string `json:"started"`
	Ended   string `json:"ended"`
	Detail  string `json:"detail"`
}

// CheckResult is one health check (D-501): when, whether it passed, and the
// HTTP code or the error it saw.
type CheckResult struct {
	At   string `json:"at"`
	OK   bool   `json:"ok"`
	Code int    `json:"code,omitempty"`
	Err  string `json:"err,omitempty"`
}

// History is one service's episodes inside the window, newest first, and its
// checks of the last healthlog.CheckWindow, oldest first; neither is nil.
type History struct {
	Name     string        `json:"name"`
	Episodes []Episode     `json:"episodes"`
	Checks   []CheckResult `json:"checks"`
}

// History reads run/health-history.jsonl (the keeper's, D-493) of every target
// and turns the events into the episodes still open or ended within
// HistoryWindow of now.
func (r Reader) History(targets []Target, now time.Time) []History {
	out := make([]History, 0, len(targets))
	for _, t := range targets {
		out = append(out, History{Name: t.Name, Episodes: episodes(healthlog.Read(t.Dir), now), Checks: checkResults(healthlog.ReadChecks(t.Dir), now)})
	}
	return out
}

func episodes(evs []healthlog.Event, now time.Time) []Episode {
	type ep struct {
		Episode
		start, end time.Time
	}
	evs = slices.Clone(evs)
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].At.Before(evs[j].At) })
	var all []*ep
	open := map[string]*ep{}
	for _, e := range evs {
		switch cur := open[e.Source]; {
		case e.State == healthlog.Bad && cur == nil:
			n := &ep{Episode: Episode{Source: e.Source, Started: e.At.UTC().Format(time.RFC3339), Detail: e.Detail}, start: e.At}
			open[e.Source] = n
			all = append(all, n)
		case e.State == healthlog.OK && cur != nil:
			cur.Ended, cur.end = e.At.UTC().Format(time.RFC3339), e.At
			delete(open, e.Source)
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].start.After(all[j].start) })
	cutoff := now.Add(-HistoryWindow)
	res := []Episode{}
	for _, e := range all {
		if e.Ended == "" || e.end.After(cutoff) {
			res = append(res, e.Episode)
		}
	}
	return res
}

func checkResults(cs []healthlog.Check, now time.Time) []CheckResult {
	cutoff := now.Add(-healthlog.CheckWindow)
	res := []CheckResult{}
	for _, c := range cs {
		if c.At.After(cutoff) {
			res = append(res, CheckResult{At: c.At.UTC().Format(time.RFC3339), OK: c.OK, Code: c.Code, Err: c.Err})
		}
	}
	return res
}
