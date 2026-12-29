package sched

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// workDB is a real work.db: the scheduler records the pid of a live session in it.
func workDB(t *testing.T, clk clock.Clock) *sqlite.DB {
	t.Helper()
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stores.Close() })
	return stores.Work
}

func TestSilentLimitFollowsPendingBashTimeout(t *testing.T) {
	w := RunWatch{SilentAfter: 15 * time.Minute, BashGrace: 5 * time.Minute}
	cases := []struct {
		name    string
		pending time.Duration
		want    time.Duration
	}{
		{"nothing pending", 0, 15 * time.Minute},
		{"a short Bash call keeps the base limit", 2 * time.Minute, 15 * time.Minute},
		{"timeout plus grace equals the base limit", 10 * time.Minute, 15 * time.Minute},
		{"a long Bash call: its timeout plus the grace", time.Hour, 65 * time.Minute},
	}
	for _, c := range cases {
		if got := silentLimit(w, model.Activity{PendingBashTimeout: c.pending}); got != c.want {
			t.Errorf("%s: limit %s, want %s", c.name, got, c.want)
		}
	}
}

// livePids is a recover.Procs whose session is alive until it is killed.
type livePids struct{ killed int }

func (l *livePids) ReadPid(string) (recover.PidFile, bool, error) {
	return recover.PidFile{Pid: 4242, StartTime: "t"}, true, nil
}
func (l *livePids) Alive(recover.PidFile) bool    { return l.killed == 0 }
func (l *livePids) ForgetPid(string) error        { return nil }
func (l *livePids) KillRun(string) ([]int, error) { l.killed++; return []int{4242}, nil }

// timeoutStage ends every session the way the real stages do when the
// scheduler gives up on it: infra "session timed out".
type timeoutStage struct{ collected int }

func (*timeoutStage) Timeout() time.Duration { return 24 * time.Hour }
func (*timeoutStage) Start(context.Context, SessionJob, func() error) (Proc, error) {
	return nil, nil
}
func (c *timeoutStage) Collect(_ context.Context, _ SessionJob, _ Proc, timedOut bool) (model.Event, error) {
	c.collected++
	if timedOut {
		return model.Event{Name: model.EventInfra, Detail: "session timed out"}, nil
	}
	return model.Event{Name: model.EventRunOK}, nil
}

func appendTo(t *testing.T, path, text string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// A session whose stream stops growing for the silence limit is killed and
// reported as session_silent with its last event in the detail; growth of the
// stream resets the count, and a pending Bash call lengthens the limit.
func TestSilentSessionIsEnded(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "stdout.log")
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	pids := &livePids{}
	secret := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a" // built at run time: a literal would trip the repository scan
	act := model.Activity{Last: "assistant tool_use Bash: go test ./... --key=" + secret}
	reads := 0
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk, Procs: pids, Watch: RunWatch{SilentAfter: 15 * time.Minute, BashGrace: 5 * time.Minute,
		Activity: func(string) (model.Activity, error) { reads++; return act, nil }}}}
	stage := &timeoutStage{}
	job := SessionJob{RunID: "r7", StepID: "R-1/S1", Role: RoleCoder, RunDir: dir}
	drive := func() (model.Event, bool) {
		t.Helper()
		ev, done, err := s.driveSession(context.Background(), stage, job)
		if err != nil {
			t.Fatal(err)
		}
		return ev, done
	}

	appendTo(t, log, "{\"type\":\"system\"}\n")
	if _, done := drive(); done {
		t.Fatal("a session that just started was ended")
	}
	clk.Advance(14 * time.Minute)
	if _, done := drive(); done || reads != 0 {
		t.Fatalf("done=%v, stream reads=%d at 14 minutes: the stream is only read once the base limit passed", done, reads)
	}
	appendTo(t, log, "{\"type\":\"assistant\"}\n") // new event: the count starts again
	if _, done := drive(); done {
		t.Fatal("a session that wrote an event was ended")
	}
	clk.Advance(14 * time.Minute)
	if _, done := drive(); done || pids.killed != 0 {
		t.Fatalf("done=%v killed=%d, want a session that is 14 minutes quiet left alone", done, pids.killed)
	}
	clk.Advance(2 * time.Minute)
	ev, done := drive()
	if !done || ev.Name != model.EventSessionSilent || pids.killed != 1 {
		t.Fatalf("event %q done=%v killed=%d, want session_silent after 16 quiet minutes", ev.Name, done, pids.killed)
	}
	if !strings.HasPrefix(ev.Detail, SilentNotePrefix+"assistant tool_use Bash: go test") {
		t.Errorf("detail %q does not say where the session went silent", ev.Detail)
	}
	if strings.Contains(ev.Detail, secret) {
		t.Errorf("detail %q carries a secret", ev.Detail)
	}
	if _, ok := s.silentRecs["r7"]; ok {
		t.Error("the silence record of an ended Run is kept")
	}

	// A pending Bash call with a long timeout is not silence until timeout + grace.
	act = model.Activity{Last: "assistant tool_use Bash", PendingBashTimeout: time.Hour}
	job.RunID, pids.killed = "r8", 0
	appendTo(t, log, "{\"type\":\"assistant\"}\n")
	drive()
	clk.Advance(64 * time.Minute)
	if _, done := drive(); done {
		t.Fatal("a session waiting on a one-hour Bash call was ended after 64 minutes")
	}
	clk.Advance(2 * time.Minute)
	if ev, done := drive(); !done || ev.Name != model.EventSessionSilent {
		t.Fatalf("event %q done=%v, want session_silent past timeout + grace", ev.Name, done)
	}

	// A planner has no step to requeue: silence is its timeout.
	job.RunID, job.Role, pids.killed = "r9", "planner", 0
	act = model.Activity{Last: "assistant text"}
	appendTo(t, log, "{\"type\":\"assistant\"}\n")
	drive()
	clk.Advance(16 * time.Minute)
	if ev, done := drive(); !done || ev.Name != model.EventInfra || !strings.HasPrefix(ev.Detail, SilentNotePrefix) {
		t.Fatalf("planner: event %q (%q) done=%v, want infra naming the silence", ev.Name, ev.Detail, done)
	}
}

// exitedPids is a session whose process is gone.
type exitedPids struct{ livePids }

func (exitedPids) Alive(recover.PidFile) bool { return false }

// restartStage is a stage whose launches write a stdout.log of their own.
type restartStage struct {
	timeoutStage
	starts int
	stdout string
}

func (r *restartStage) Start(_ context.Context, job SessionJob, lock func() error) (Proc, error) {
	if err := lock(); err != nil {
		return nil, err
	}
	r.starts++
	return nil, os.WriteFile(filepath.Join(job.RunDir, "stdout.log"), []byte(r.stdout), 0o600)
}

// A session that ends on a retryable API error without a result is started
// once more in the same Run; the second such end takes the ordinary flow.
func TestApiErrorSessionRerunOnce(t *testing.T) {
	dir := t.TempDir()
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	stage := &restartStage{stdout: "API Error: 529 overloaded_error\n"}
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(stage.stdout), 0o600); err != nil {
		t.Fatal(err)
	}
	var reasons int
	s := &Scheduler{procs: map[string]Proc{}, d: Deps{DB: workDB(t, clk), Clock: clk, Procs: &exitedPids{}, Watch: RunWatch{RetryableEnd: func(runDir string) (string, bool) {
		raw, _ := os.ReadFile(filepath.Join(runDir, "stdout.log"))
		reasons++
		return "API Error: 529", strings.Contains(string(raw), "overloaded_error")
	}}}}
	job := SessionJob{RunID: "r1", StepID: "R-1/S1", Role: RoleReviewer, RunDir: dir}

	ev, done, err := s.driveSession(context.Background(), stage, job)
	if err != nil || done || ev.Name != "" || stage.starts != 1 {
		t.Fatalf("first end: event %q done=%v err=%v starts=%d, want a relaunch and no event", ev.Name, done, err, stage.starts)
	}
	if _, err := os.Stat(filepath.Join(dir, "api-error-stdout.log")); err != nil {
		t.Errorf("the log of the first launch was not kept: %v", err)
	}
	ev, done, err = s.driveSession(context.Background(), stage, job) // the relaunch ended the same way
	if err != nil || !done || ev.Name != model.EventRunOK || stage.starts != 1 || stage.collected != 1 {
		t.Fatalf("second end: event %q done=%v err=%v starts=%d collected=%d, want the ordinary flow", ev.Name, done, err, stage.starts, stage.collected)
	}

	// A result file, or an error that is not retryable, is never rerun.
	dir2 := t.TempDir()
	job2 := SessionJob{RunID: "r2", StepID: "R-1/S2", Role: RoleCoder, RunDir: dir2}
	if err := os.WriteFile(filepath.Join(dir2, "stdout.log"), []byte(stage.stdout), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir2, "result.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, done, err := s.driveSession(context.Background(), stage, job2); err != nil || !done || stage.starts != 1 {
		t.Fatalf("with a result: done=%v err=%v starts=%d, want it ingested without a rerun", done, err, stage.starts)
	}
}

// watchedPids counts the CPU watchdogs put back on sessions.
type watchedPids struct {
	livePids
	watches int
}

func (w *watchedPids) Watch(string, int) { w.watches++ }

// An adopted session gets its CPU watchdog back once, however many ticks see
// it; a session this process started has the launcher's watchdog already
// (D-680).
func TestAdoptedSessionWatchedOnce(t *testing.T) {
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	pids := &watchedPids{}
	s := &Scheduler{d: Deps{DB: workDB(t, clk), Clock: clk, Procs: pids},
		procs: map[string]Proc{"mine": startedProc{}}}
	for range 3 {
		for _, id := range []string{"adopted", "mine"} {
			job := SessionJob{RunID: id, Role: RoleCoder, RunDir: t.TempDir()}
			if _, _, err := s.driveSession(context.Background(), &timeoutStage{}, job); err != nil {
				t.Fatal(err)
			}
		}
	}
	if pids.watches != 1 {
		t.Errorf("%d watchdogs attached, want one for the adopted session only", pids.watches)
	}
}

// startedProc is the handle of a session this process started.
type startedProc struct{}

func (startedProc) Done() <-chan struct{} { return nil }
