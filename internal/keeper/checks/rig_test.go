package checks_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/checks"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// rig runs a Checker over declared services on a fake clock: every tick is
// one minute and one Poll, and every owner notice lands in notes.
type rig struct {
	t        *testing.T
	home     string
	clk      *clock.Fake
	notes    []string
	healthy  bool
	probeErr string // when set, the probe got no answer and this is why
	freePct  uint64
	docker   *fakeDocker
	all      []*services.Service
	c        *checks.Checker

	maxRead, maxEntries int
}

// fakeDocker answers `docker compose logs` from out once, and remembers the
// since of every ask.
type fakeDocker struct {
	out    string
	err    error
	sinces []time.Time
}

func (f *fakeDocker) Logs(_ context.Context, _ *services.Service, _ int, since time.Time) (string, error) {
	f.sinces = append(f.sinces, since)
	out := f.out
	f.out = ""
	return out, f.err
}

func newRig(t *testing.T, toml string) *rig {
	t.Helper()
	r := &rig{t: t, home: t.TempDir(), clk: clock.NewFake(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)),
		healthy: true, freePct: 50, docker: &fakeDocker{}}
	r.declare(toml)
	return r
}

// declare replaces the services and starts a keeper that knows no memory but
// what is on disk.
func (r *rig) declare(toml string) {
	r.t.Helper()
	m, err := services.Parse(r.home, toml)
	if err != nil {
		r.t.Fatal(err)
	}
	r.all = r.all[:0]
	for _, s := range m {
		r.all = append(r.all, s)
	}
	r.restart()
}

func (r *rig) restart() {
	r.c = &checks.Checker{
		Clock: r.clk, Home: r.home, Docker: r.docker, MaxRead: r.maxRead, MaxEntries: r.maxEntries,
		FileBytes: func(fi fs.FileInfo) int64 { return fi.Size() * dataScale },
		Notify:    func(s string) { r.notes = append(r.notes, s) },
		Probe: func(context.Context, string) supervise.Probe {
			switch {
			case r.probeErr != "":
				return supervise.Probe{Err: r.probeErr}
			case r.healthy:
				return supervise.Probe{OK: true, Code: 200}
			}
			return supervise.Probe{Code: 503}
		},
		Free: func(string) (free, total uint64, err error) { return r.freePct, 100, nil },
	}
}

func (r *rig) svc(name string) *services.Service {
	for _, s := range r.all {
		if s.Name == name {
			return s
		}
	}
	r.t.Fatalf("no service %s", name)
	return nil
}

// tick moves the clock a minute and runs one Poll.
func (r *rig) tick() {
	r.t.Helper()
	r.clk.Advance(time.Minute)
	r.c.Poll(context.Background(), r.all)
}

func (r *rig) ticks(n int) {
	r.t.Helper()
	for range n {
		r.tick()
	}
}

// expect asserts the notices since the last expect, exactly, and forgets them.
func (r *rig) expect(want ...string) {
	r.t.Helper()
	if !reflect.DeepEqual(r.notes, want) && !(len(r.notes) == 0 && len(want) == 0) {
		r.t.Fatalf("notices:\n got %q\nwant %q", r.notes, want)
	}
	r.notes = nil
}

// live records the test process as the service's running process.
func (r *rig) live(name string) {
	r.t.Helper()
	pid := os.Getpid()
	start, _, ok := supervise.ProcInfo(pid)
	if !ok {
		r.t.Fatal("ps cannot see the test process")
	}
	raw, _ := json.Marshal(supervise.PidFile{Pid: pid, StartTime: start})
	testkit.WriteFile(r.t, filepath.Join(r.svc(name).Dir, "run", supervise.PidFileName), string(raw))
}

func (r *rig) logPath(name string) string {
	s := r.svc(name)
	return supervise.Spec{Name: s.Name, Dir: s.Dir}.LogPath()
}

// appendLog adds text to the end of the service's log.
func (r *rig) appendLog(name, text string) {
	r.t.Helper()
	p := r.logPath(name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		r.t.Fatal(err)
	}
	if _, err := f.WriteString(text); err != nil {
		r.t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		r.t.Fatal(err)
	}
}

// errLines is n lines the default pattern matches.
func errLines(n int) string { return strings.Repeat("ERROR something broke\n", n) }

// window adds n matching lines to log of name and runs a 10 minute window; the
// last tick closes it.
func (r *rig) window(name string, n int) {
	r.t.Helper()
	r.appendLog(name, errLines(n))
	r.ticks(10)
}

// warm runs six quiet windows: the history error_spike needs before it alerts.
func (r *rig) warm() {
	r.t.Helper()
	r.ticks(60)
	r.expect()
}

// sinceText is how status prints a problem start of the fake clock's now.
func (r *rig) sinceText() string {
	return "（自 " + r.clk.Now().Local().Format("01-02 15:04") + "）"
}

const ext = `
[services.ext]
way = "external"
run = ["/bin/ext"]
health = "http://127.0.0.1:1/health"
`

// extWith is the external service ext with a check table.
func extWith(check string) string { return ext + "[services.ext.check]\n" + check + "\n" }
