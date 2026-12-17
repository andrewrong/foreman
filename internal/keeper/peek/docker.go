package peek

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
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
// no more; supervise.HealthWindow).
const HistoryWindow = 7 * 24 * time.Hour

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

// History is one service's episodes inside the window, newest first; never nil.
type History struct {
	Name     string    `json:"name"`
	Episodes []Episode `json:"episodes"`
}

type healthEvent struct {
	At     time.Time `json:"at"`
	Source string    `json:"source"`
	State  string    `json:"state"`
	Detail string    `json:"detail"`
}

// History reads run/health-history.jsonl (the keeper's, D-493) of every target
// and turns the events into the episodes still open or ended within
// HistoryWindow of now.
func (r Reader) History(targets []Target, now time.Time) []History {
	out := make([]History, 0, len(targets))
	for _, t := range targets {
		out = append(out, History{Name: t.Name, Episodes: episodes(filepath.Join(t.Dir, "run", "health-history.jsonl"), now)})
	}
	return out
}

func episodes(path string, now time.Time) []Episode {
	type ep struct {
		Episode
		start, end time.Time
	}
	raw, _ := os.ReadFile(path)
	var evs []healthEvent
	for _, l := range strings.Split(string(raw), "\n") {
		var e healthEvent
		if json.Unmarshal([]byte(l), &e) == nil && e.Source != "" && !e.At.IsZero() {
			evs = append(evs, e)
		}
	}
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].At.Before(evs[j].At) })
	var all []*ep
	open := map[string]*ep{}
	for _, e := range evs {
		switch cur := open[e.Source]; {
		case e.State == "bad" && cur == nil:
			n := &ep{Episode: Episode{Source: e.Source, Started: e.At.UTC().Format(time.RFC3339), Detail: e.Detail}, start: e.At}
			open[e.Source] = n
			all = append(all, n)
		case e.State == "ok" && cur != nil:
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
