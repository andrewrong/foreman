// Package peek reads the keeper's state files without writing anything and
// without importing the keeper's packages (D-490): foreman web shows service
// health from run/pid.json, run/checks.json, run/state.json, run/stopped and
// deploy.jsonl even while foremand is down. The file formats are the keeper's
// (supervise.PidFile, CheckState, State and deploy.Record); the structs here
// decode only the fields shown.
//
// The keeper writes those files only when their content changes (D-488), so
// neither mtime nor any field proves the keeper is alive. The one liveness
// signal is the flock keeper.lock; without a running keeper, or without a file
// to read, the verdict is "unknown", never "ok".
package peek

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/andrewrong/foreman/internal/procid"
)

// Service statuses. Only OK means healthy, and it needs evidence from every
// source: a live process, a readable checks.json and a running keeper.
const (
	OK      = "ok"
	Problem = "problem" // health failing, an open check problem, or unavailable
	Down    = "down"    // the recorded process is gone
	Stopped = "stopped" // the owner stopped it
	Unknown = "unknown" // missing, unreadable or unsupervised data
)

// Keeper states (the keeper.lock probe).
const (
	KeeperRunning    = "running"
	KeeperNotRunning = "not_running"
	KeeperUnknown    = "unknown"
)

// Process liveness as the probe reports it.
const (
	Live = "live"
	Dead = "dead"
)

// PsEnv overrides the ps binary, as the keeper's own probe does.
const PsEnv = "KEEPER_PS"

// Target is one service directory to read.
type Target struct {
	Name string
	Dir  string
	// Way and Project are shown as declared in services.toml (Project is the
	// repo); Way may be empty, a docker-way service is then told by its watch
	// record.
	Way     string
	Project string
}

// Snapshot is what the files say at one moment. Services is never nil.
type Snapshot struct {
	Keeper   string    `json:"keeper"`
	Services []Service `json:"services"`
}

// Service is one service's view. Slices are never nil; times are RFC3339 UTC.
type Service struct {
	Name        string       `json:"name"`
	Way         string       `json:"way"`
	Project     string       `json:"project"`
	Status      string       `json:"status"`
	Since       string       `json:"since"`  // when the status began, when known (docker way)
	Detail      string       `json:"detail"` // why, when the watch says
	Version     string       `json:"version"`
	HealthBad   int          `json:"health_bad"`
	Problems    []ProblemRow `json:"problems"`
	Unavailable *Unavailable `json:"unavailable"`
	LastDeploy  *Deploy      `json:"last_deploy"`
	Sources     Sources      `json:"sources"`
}

// ProblemRow is one open check problem.
type ProblemRow struct {
	Key    string `json:"key"`
	Since  string `json:"since"`
	Detail string `json:"detail"`
}

// Unavailable is run/state.json: why the keeper sees the service as down.
type Unavailable struct {
	Reason string `json:"reason"`
	Since  string `json:"since"`
}

// Deploy is the last line of deploy.jsonl.
type Deploy struct {
	Time    string  `json:"time"`
	From    string  `json:"from"`
	To      string  `json:"to"`
	Result  string  `json:"result"`
	Detail  string  `json:"detail"`
	Seconds float64 `json:"seconds"`
}

// Sources says what was found per file: pid is live, dead, unknown (ps told
// nothing), missing or unreadable; checks and deploy are present, missing or
// unreadable.
type Sources struct {
	Pid    string `json:"pid"`
	Checks string `json:"checks"`
	Deploy string `json:"deploy"`
}

// Reader reads under Home. Probe tells whether the process of a pid.json is
// still the service (Live, Dead or Unknown); nil uses ps.
type Reader struct {
	Home  string
	Probe func(pid int, start string) string
}

// KeeperState probes <home>/run/keeper.lock: the keeper holds an exclusive
// flock for as long as it runs (cmd/foreman keeper), so a shared lock that
// cannot be taken means it is running.
func KeeperState(home string) string {
	f, err := os.Open(filepath.Join(home, "run", "keeper.lock"))
	if errors.Is(err, os.ErrNotExist) {
		return KeeperNotRunning
	}
	if err != nil {
		return KeeperUnknown
	}
	defer f.Close()
	switch err := syscall.Flock(int(f.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
	case err == nil:
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		return KeeperNotRunning
	case errors.Is(err, syscall.EWOULDBLOCK):
		return KeeperRunning
	}
	return KeeperUnknown
}

// Discover lists the services to show: declared are the keeper's own list
// (name and directory); every directory under <home>/services not declared is
// added with that path (the built-in services live there). Sorted by name.
func Discover(home string, declared []Target) []Target {
	seen := map[string]bool{}
	var out []Target
	for _, t := range declared {
		if !seen[t.Name] {
			seen[t.Name] = true
			out = append(out, t)
		}
	}
	ents, _ := os.ReadDir(filepath.Join(home, "services"))
	for _, e := range ents {
		if e.IsDir() && !seen[e.Name()] {
			out = append(out, Target{Name: e.Name(), Dir: filepath.Join(home, "services", e.Name())})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Read reads every target.
func (r Reader) Read(targets []Target) Snapshot {
	snap := Snapshot{Keeper: KeeperState(r.Home), Services: []Service{}}
	for _, t := range targets {
		snap.Services = append(snap.Services, r.service(t, snap.Keeper))
	}
	return snap
}

type pidFile struct {
	Pid       int    `json:"pid"`
	StartTime string `json:"start_time"`
}

type checkFile struct {
	Problems  map[string]struct{ Since, Detail string } `json:"problems"`
	HealthBad int                                       `json:"health_bad"`
}

func (r Reader) service(t Target, keeper string) Service {
	s := Service{Name: t.Name, Way: t.Way, Project: t.Project, Problems: []ProblemRow{}}
	run := filepath.Join(t.Dir, "run")
	s.Sources.Pid = r.pid(run)
	var ck checkFile
	s.Sources.Checks = readJSON(filepath.Join(run, "checks.json"), &ck)
	if s.Sources.Checks == "present" {
		s.HealthBad = ck.HealthBad
		for k, p := range ck.Problems {
			s.Problems = append(s.Problems, ProblemRow{Key: k, Since: rfc(p.Since), Detail: p.Detail})
		}
		sort.Slice(s.Problems, func(i, j int) bool { return s.Problems[i].Key < s.Problems[j].Key })
	}
	var st Unavailable
	if readJSON(filepath.Join(run, "state.json"), &st) == "present" && st.Reason != "" {
		st.Since = rfc(st.Since)
		s.Unavailable = &st
	}
	s.LastDeploy, s.Sources.Deploy = lastDeploy(filepath.Join(t.Dir, "deploy.jsonl"))
	if dest, err := os.Readlink(filepath.Join(t.Dir, "current")); err == nil {
		s.Version = filepath.Base(dest)
	}
	_, stopped := os.Stat(filepath.Join(run, "stopped"))
	rec, have := dockerRecord(run)
	if s.Way == "" && have {
		s.Way = WayDocker
	}
	if s.Way == WayDocker {
		dockerVerdict(&s, rec, have, stopped == nil, keeper)
		return s
	}
	s.Status = verdict(s, stopped == nil, keeper)
	return s
}

// verdict is the one place a service can become "ok": every source must back
// it. Anything missing leaves it unknown.
func verdict(s Service, stopped bool, keeper string) string {
	switch {
	case stopped:
		return Stopped
	case s.Sources.Pid == Dead:
		return Down
	case s.Sources.Pid != Live:
		return Unknown
	case keeper != KeeperRunning || s.Sources.Checks != "present":
		return Unknown
	case s.Unavailable != nil || s.HealthBad > 0 || len(s.Problems) > 0:
		return Problem
	}
	return OK
}

// pid is the Sources.Pid value.
func (r Reader) pid(run string) string {
	var p pidFile
	switch got := readJSON(filepath.Join(run, "pid.json"), &p); {
	case got != "present":
		return got
	case p.Pid <= 0:
		return "unreadable"
	}
	probe := r.Probe
	if probe == nil {
		probe = psProbe
	}
	return probe(p.Pid, p.StartTime)
}

// psProbe mirrors supervise.PidFile.Probe: the process must exist and have
// the recorded start time.
func psProbe(pid int, start string) string {
	ps := os.Getenv(PsEnv)
	got, zombie, ok := procid.Info(ps, pid)
	switch {
	case ok && !zombie && procid.Same(ps, pid, got, start):
		return Live
	case ok && !zombie && start == "":
		return Unknown
	case ok || errors.Is(syscall.Kill(pid, 0), syscall.ESRCH):
		return Dead
	}
	return Unknown
}

// readJSON decodes path into v: "present", "missing" or "unreadable".
func readJSON(path string, v any) string {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing"
	}
	if err != nil || json.Unmarshal(raw, v) != nil {
		return "unreadable"
	}
	return "present"
}

func lastDeploy(path string) (*Deploy, string) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, "missing"
	}
	if err != nil {
		return nil, "unreadable"
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		var d Deploy
		if json.Unmarshal([]byte(lines[i]), &d) == nil && d.Result != "" {
			d.Time = rfc(d.Time)
			return &d, "present"
		}
	}
	return nil, "missing"
}

// rfc renders a stored time as RFC3339 UTC; text that does not parse is kept.
func rfc(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.UTC().Format(time.RFC3339)
}
