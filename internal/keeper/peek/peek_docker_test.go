package peek

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

const dockerRunning = `{"state":"running","since":"2026-12-16T08:00:00Z"}`

// test:peek-docker-way-status (D-493): a docker-way service has no pid.json;
// its health is the keeper's container watch (docker-watch.json). It is
// shown as what the watch last saw, and stays unknown only when there is no
// watch record, docker did not answer, or no keeper is running to have
// written it.
func TestPeekDockerWayStatus(t *testing.T) {
	cases := []struct {
		name       string
		files      map[string]string
		keeper     bool
		want       string
		wantSince  string
		wantDetail string
	}{
		{"running", map[string]string{"run/docker-watch.json": dockerRunning}, true, OK, "2026-12-16T08:00:00Z", ""},
		{"no watch record yet", map[string]string{}, true, Unknown, "", ""},
		{"watch record, keeper not running", map[string]string{"run/docker-watch.json": dockerRunning}, false, Unknown, "", ""},
		{"docker did not answer", map[string]string{"run/docker-watch.json": `{"state":"unknown","since":"2026-12-16T08:00:00Z","detail":"cannot connect"}`}, true, Unknown, "", "cannot connect"},
		{"container stopped", map[string]string{"run/docker-watch.json": `{"state":"stopped","since":"2026-12-16T09:30:00Z","detail":"container web-1 exited","bad":2}`}, true, Down, "2026-12-16T09:30:00Z", "container web-1 exited"},
		{"container unhealthy", map[string]string{"run/docker-watch.json": `{"state":"unhealthy","since":"2026-12-16T09:00:00+08:00","detail":"web-1 unhealthy"}`}, true, Problem, "2026-12-16T01:00:00Z", "web-1 unhealthy"},
		{"running with an open check problem", map[string]string{"run/docker-watch.json": dockerRunning,
			"run/checks.json": `{"problems":{"error_spike":{"since":"2026-12-16T10:00:00Z","detail":"errors up"}}}`}, true, Problem, "2026-12-16T10:00:00Z", ""},
		{"owner stopped it", map[string]string{"run/docker-watch.json": `{"state":"","since":"0001-01-01T00:00:00Z"}`, "run/stopped": ""}, true, Stopped, "", ""},
		{"unreadable record", map[string]string{"run/docker-watch.json": `{`}, true, Unknown, "", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home, dir := fixture(t, c.files)
			if c.keeper {
				holdKeeperLock(t, home)
			}
			s := Reader{Home: home, Probe: dead}.Read([]Target{{Name: "svc", Dir: dir, Way: "docker", Project: "acme/svc"}}).Services[0]
			if s.Status != c.want || s.Way != "docker" || s.Project != "acme/svc" || s.Since != c.wantSince || s.Detail != c.wantDetail {
				t.Fatalf("got status=%q way=%q project=%q since=%q detail=%q, want %q since %q detail %q",
					s.Status, s.Way, s.Project, s.Since, s.Detail, c.want, c.wantSince, c.wantDetail)
			}
		})
	}
}

// A discovered directory the keeper does not declare is told apart by its
// files: a docker watch record makes it docker-way.
func TestPeekDockerWayFromRecord(t *testing.T) {
	home, dir := fixture(t, map[string]string{"run/docker-watch.json": dockerRunning})
	holdKeeperLock(t, home)
	s := Reader{Home: home, Probe: dead}.Read([]Target{{Name: "svc", Dir: dir}}).Services[0]
	if s.Status != OK || s.Way != "docker" {
		t.Fatalf("status=%q way=%q", s.Status, s.Way)
	}
}

// test:peek-health-history-episodes (D-493): the keeper's health events become
// episodes: a bad event and the ok that follows it from the same source; a bad
// one with no ok yet is ongoing; the window drops old ones; newest first; a
// service with no file has none, and the answer is [] not null.
func TestPeekHealthHistoryEpisodes(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	home, dir := fixture(t, map[string]string{"run/health-history.jsonl": `{"at":"2026-12-01T00:00:00Z","source":"docker","state":"bad","detail":"too old"}
{"at":"2026-12-01T01:00:00Z","source":"docker","state":"ok"}
{"at":"2026-12-12T00:00:00Z","source":"docker","state":"bad","detail":"container web-1 exited"}
{"at":"2026-12-12T00:07:00Z","source":"health_fail","state":"bad","detail":"3 failures"}
not json
{"at":"2026-12-12T01:00:00Z","source":"docker","state":"ok"}
{"at":"2026-12-16T20:00:00Z","source":"docker","state":"bad","detail":"web-1 unhealthy"}
{"at":"2026-12-16T21:00:00Z","source":"error_spike","state":"ok"}
`})
	other := filepath.Join(home, "services", "none")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	got := Reader{Home: home}.History([]Target{{Name: "svc", Dir: dir}, {Name: "none", Dir: other}}, now)
	want := []Episode{
		{Source: "docker", Started: "2026-12-16T20:00:00Z", Ended: "", Detail: "web-1 unhealthy"},
		{Source: "health_fail", Started: "2026-12-12T00:07:00Z", Ended: "", Detail: "3 failures"},
		{Source: "docker", Started: "2026-12-12T00:00:00Z", Ended: "2026-12-12T01:00:00Z", Detail: "container web-1 exited"},
	}
	if len(got) != 2 || got[0].Name != "svc" || len(got[0].Episodes) != len(want) {
		t.Fatalf("history = %+v", got)
	}
	for i := range want {
		if got[0].Episodes[i] != want[i] {
			t.Errorf("episode %d = %+v, want %+v", i, got[0].Episodes[i], want[i])
		}
	}
	if got[1].Name != "none" || got[1].Episodes == nil || len(got[1].Episodes) != 0 {
		t.Fatalf("service without a file = %+v, want an empty non-nil list", got[1])
	}
}

// test:peek-health-checks (D-501): History carries the checks of the last 24
// hours oldest first (a check older than the window is dropped, a damaged line
// skipped), with the code or error each saw; a service with no log has [] not
// null.
func TestPeekHealthChecks(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	home, dir := fixture(t, map[string]string{"run/health-checks.jsonl": `{"at":"2026-12-16T11:00:00Z","ok":true,"code":200}
{"at":"2026-12-16T13:00:00Z","ok":true,"code":200}
not json
{"at":"2026-12-17T09:00:00Z","ok":false,"code":503}
{"at":"2026-12-17T09:01:00Z","ok":false,"err":"connection refused"}
`})
	other := filepath.Join(home, "services", "none")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	got := Reader{Home: home}.History([]Target{{Name: "svc", Dir: dir}, {Name: "none", Dir: other}}, now)
	want := []CheckResult{
		{At: "2026-12-16T13:00:00Z", OK: true, Code: 200},
		{At: "2026-12-17T09:00:00Z", Code: 503},
		{At: "2026-12-17T09:01:00Z", Err: "connection refused"},
	}
	if !reflect.DeepEqual(got[0].Checks, want) {
		t.Fatalf("checks = %+v, want %+v", got[0].Checks, want)
	}
	if got[1].Checks == nil || len(got[1].Checks) != 0 {
		t.Fatalf("service without a log = %+v, want an empty non-nil list", got[1].Checks)
	}
}
