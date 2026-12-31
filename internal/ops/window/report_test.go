package window

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

type started struct {
	path      string
	argv, env []string
	dir       string
}

const (
	reportPane = "w1:p3"
	reportID   = "0f8b6a52-1111-4222-8333-944455556666"
)

func inHerdr(r *rig) {
	r.environ = append(r.environ, "HERDR_PANE_ID="+reportPane)
}

func wantReport(id string, at time.Time) []string {
	return []string{"pane", "report-agent-session", reportPane, "--source", "herdr:claude", "--agent", "claude", "--agent-session-id", id,
		"--session-start-source", "resume", "--seq", strconv.FormatInt(at.UnixNano(), 10)}
}

// fakePane is herdr 0.9.5 as probed for D-688: report-agent-session always
// succeeds, but it is ignored when it would replace an id without
// --session-start-source, or when a seq was recorded and its own seq is missing
// or not higher.
type fakePane struct {
	held    string
	seq     int64
	stuck   bool  // ignores every report
	readErr error // makes `herdr pane get` fail
}

func argOf(args []string, name string) string {
	if i := slices.Index(args, name); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

func (p *fakePane) report(args []string) {
	id := argOf(args, "--agent-session-id")
	seq, _ := strconv.ParseInt(argOf(args, "--seq"), 10, 64)
	replaces := p.held != "" && p.held != id && argOf(args, "--session-start-source") == ""
	if p.stuck || replaces || (p.seq != 0 && seq <= p.seq) {
		return
	}
	p.held, p.seq = id, max(seq, p.seq)
}

func (p *fakePane) get() ([]byte, error) {
	if p.readErr != nil {
		return nil, p.readErr
	}
	if p.held == "" {
		return []byte(`{"result":{"pane":{"pane_id":"w1:p3"}}}`), nil
	}
	return []byte(`{"result":{"pane":{"agent_session":{"agent":"claude","kind":"id","source":"herdr:claude","value":"` + p.held + `"}}}}`), nil
}

const (
	windowPid = 4242
	otherID   = "d12dd76c-2222-4333-8444-955566667777"
	thirdID   = "5a5a5a5a-3333-4444-8555-966677778888"
)

func watcherArgv(r *rig, before string) []string {
	return []string{r.exe, "window", "_report", "p0-req", reportPane, before, "4242"}
}

// follower runs `window _report` in the background on the rig's fake clock and
// herdr; step records an id the way the SessionStart hook does and lets one poll
// run; stop ends the window and returns the exit code.
type follower struct {
	r    *rig
	done chan int
}

func startFollower(r *rig, before string) *follower {
	f := &follower{r: r, done: make(chan int, 1)}
	go func() { f.done <- r.run("_report", "p0-req", reportPane, before, "4242") }()
	r.clk.BlockUntil(1)
	return f
}

func (f *follower) step(id string) {
	if id != "" {
		f.r.write(f.r.win("p0-req", "session"), id+"\n")
	}
	f.r.clk.AdvanceWhenBlocked(1, time.Second)
	f.r.clk.BlockUntil(1)
}

func (f *follower) stop() int {
	f.r.gone.Store(true)
	f.r.clk.AdvanceWhenBlocked(1, time.Second)
	return <-f.done
}

func (f *follower) reports() (ids []string) {
	for _, c := range f.r.herdrCalls {
		if len(c) > 1 && c[0] == "pane" && c[1] == "report-agent-session" {
			ids = append(ids, argOf(c, "--agent-session-id"))
		}
	}
	return ids
}

// test:window-reports-new-session-to-herdr (D-419, D-517)
func TestWindowReportsNewSessionToHerdr(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if r.herdr("pane", "report-agent-session") != nil {
		t.Fatal("reported before a session exists")
	}
	if len(r.started) != 1 {
		t.Fatalf("started %d processes, want the follower: %+v", len(r.started), r.started)
	}
	w := r.started[0]
	if want := watcherArgv(r, "-"); !slices.Equal(w.argv, want) {
		t.Fatalf("follower argv %q, want %q", w.argv, want)
	}
	for _, kv := range []string{"HERDR_PANE_ID=" + reportPane, "HERDR_SOCKET_PATH=/x/herdr.sock", "FOREMAN_HOME=" + r.home} {
		if !slices.Contains(w.env, kv) {
			t.Errorf("follower runs outside the sandbox and needs %s: %q", kv, w.env)
		}
	}

	// The follower waits for the SessionStart hook's record, then reports.
	f := startFollower(r, "-")
	f.step("")
	if got := f.reports(); got != nil {
		t.Fatalf("reported %q with no session recorded", got)
	}
	f.step(reportID)
	if got, want := r.herdr("pane", "report-agent-session"), wantReport(reportID, r.clk.Now()); !slices.Equal(got, want) {
		t.Fatalf("herdr call %q, want %q", got, want)
	}
	if r.pane.held != reportID {
		t.Fatalf("herdr holds %q, want %q", r.pane.held, reportID)
	}
	if code := f.stop(); code != 0 {
		t.Fatalf("_report exit %d: %s", code, r.errOut.String())
	}
}

// test:window-report-follows-session-changes (D-517): /clear and an in-app
// resume record a new id; each is reported once, in order.
func TestWindowReportFollowsSessionChanges(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	f := startFollower(r, "-")
	f.step(reportID)
	f.step(otherID) // /clear
	f.step(thirdID) // resume inside the app
	if got, want := f.reports(), []string{reportID, otherID, thirdID}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
	if r.pane.held != thirdID {
		t.Fatalf("herdr holds %q, want %q", r.pane.held, thirdID)
	}
	f.stop()
}

// test:window-report-skips-repeated-session (D-517): the same id, or the id the
// window started with, is not reported again.
func TestWindowReportSkipsRepeatedSession(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	f := startFollower(r, reportID)
	f.step(reportID) // the old id never counts as new
	f.step(otherID)
	f.step(otherID)
	f.step(otherID)
	f.step(reportID) // going back is a change
	if got, want := f.reports(), []string{otherID, reportID}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
	f.stop()
}

// test:window-report-ends-with-window (D-517): when the window's process is
// gone the follower exits at its next poll and reports nothing more.
func TestWindowReportEndsWithWindow(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	f := startFollower(r, "-")
	f.step(reportID)
	r.write(r.win("p0-req", "session"), otherID+"\n")
	if code := f.stop(); code != 0 {
		t.Fatalf("exit %d: %s", code, r.errOut.String())
	}
	if got, want := f.reports(), []string{reportID}; !slices.Equal(got, want) {
		t.Fatalf("reported %q after the window ended, want %q", got, want)
	}
}

// test:window-report-survives-herdr-failure (D-517): a failed call is a
// warning; the next change is reported.
func TestWindowReportSurvivesHerdrFailure(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	f := startFollower(r, "-")
	r.reportErr = errors.New("herdr: boom")
	f.step(reportID)
	if !strings.Contains(r.errOut.String(), "boom") {
		t.Errorf("failure not logged: %q", r.errOut.String())
	}
	r.reportErr = nil
	f.step(otherID)
	if got, want := f.reports(), []string{reportID, otherID}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
	if code := f.stop(); code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// test:window-report-follower-needs-pane (D-517): the follower refuses a bad
// pane or pid, and outside herdr none is started.
func TestWindowReportFollowerNeedsPane(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if len(r.started) != 0 {
		t.Fatalf("outside herdr a follower started: %+v", r.started)
	}
	for _, args := range [][]string{
		{"_report", "p0-req", "", "-", "4242"},
		{"_report", "p0-req", "--pane", "-", "4242"},
		{"_report", "p0-req", reportPane, "-", "x"},
		{"_report", "p0-req", reportPane, "-"},
	} {
		if code := r.run(args...); code != 2 {
			t.Errorf("%q exit %d, want 2", args, code)
		}
	}
}

// test:window-report-ignores-previous-session (D-419)
func TestWindowReportIgnoresPreviousSession(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.ok("_exec", "p0-req")
	if want := watcherArgv(r, reportID); !slices.Equal(r.started[0].argv, want) {
		t.Fatalf("follower argv %q, want %q", r.started[0].argv, want)
	}
}

// test:window-reports-resumed-session-to-herdr (D-419)
func TestWindowReportsResumedSessionToHerdr(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.pane.held = otherID // herdr kept the pane's earlier id
	r.ok("_exec", "p0-req", "-c")
	if got, want := r.herdr("pane", "report-agent-session"), wantReport(reportID, r.clk.Now()); !slices.Equal(got, want) {
		t.Fatalf("herdr call %q, want %q", got, want)
	}
	if r.pane.held != reportID {
		t.Fatalf("herdr holds %q, want %q", r.pane.held, reportID)
	}
	// The follower starts too, from the id just reported, to see /clear later.
	if r.flag("--resume") != reportID || len(r.started) != 1 || !slices.Equal(r.started[0].argv, watcherArgv(r, reportID)) {
		t.Errorf("resume argv %q, followers %+v", r.argv, r.started)
	}
}

// test:window-report-needs-pane-id (D-419)
func TestWindowReportNeedsPaneId(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if len(r.started) != 0 || r.argv == nil {
		t.Fatalf("outside herdr a watcher started: %+v", r.started)
	}
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.ok("_exec", "p0-req", "-c")
	if r.herdr("pane", "report-agent-session") != nil || len(r.started) != 0 || r.argv == nil {
		t.Fatalf("outside herdr: calls %q, watchers %+v", r.herdrCalls, r.started)
	}
}

// test:window-report-failure-is-warning (D-419)
func TestWindowReportFailureIsWarning(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.reportErr = errors.New("herdr: boom")
	r.ok("_exec", "p0-req", "-c")
	if r.argv == nil || !strings.Contains(r.errOut.String(), "boom") {
		t.Errorf("resume with a failing herdr: argv %q, stderr %q", r.argv, r.errOut.String())
	}
	// The id is not reported yet, so the follower is told to report it (D-688).
	if len(r.started) != 1 || !slices.Equal(r.started[0].argv, watcherArgv(r, "-")) {
		t.Errorf("followers %+v, want one with %q", r.started, watcherArgv(r, "-"))
	}
	r.startErr = errors.New("no fork")
	r.ok("_exec", "p0-req")
	if r.argv == nil || !strings.Contains(r.errOut.String(), "no fork") {
		t.Errorf("new window with a failing watcher: argv %q, stderr %q", r.argv, r.errOut.String())
	}
}

// test:window-sandbox-still-hides-herdr (D-419, D-373)
func TestWindowSandboxStillHidesHerdr(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	for _, kv := range r.env {
		if strings.HasPrefix(kv, "HERDR_") {
			t.Errorf("sandboxed session inherits %s", kv)
		}
	}
	profile := r.read(r.prefixed("--append-profile="))
	i := strings.Index(profile, "(deny network-outbound")
	if i < 0 || !strings.Contains(profile[i:], "/x/herdr.sock") || !strings.Contains(profile[i:], "herdr") {
		t.Errorf("profile does not deny herdr's socket:\n%s", profile)
	}
}

// test:window-report-seq-survives-restart (D-688): a reporter started again, on a
// clock that has not moved or has stepped back, still sends a higher seq.
func TestWindowReportSeqSurvivesRestart(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.ok("_exec", "p0-req", "-c")
	first := r.pane.seq
	r.write(r.win("p0-req", "session"), otherID+"\n")
	r.ok("_exec", "p0-req", "-c")
	if r.pane.held != otherID || r.pane.seq <= first {
		t.Fatalf("herdr holds %q seq %d, want %q above %d", r.pane.held, r.pane.seq, otherID, first)
	}
	r.clk = clock.NewFake(r.clk.Now().Add(-time.Hour))
	r.write(r.win("p0-req", "session"), thirdID+"\n")
	r.ok("_exec", "p0-req", "-c")
	if r.pane.held != thirdID {
		t.Fatalf("after the clock stepped back herdr holds %q, want %q", r.pane.held, thirdID)
	}
}

// test:window-report-retries-failed-report (D-688): an id counts as reported
// only after success; a failed one is sent again at each poll, and no more.
func TestWindowReportRetriesFailedReport(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	f := startFollower(r, "-")
	r.reportErr = errors.New("herdr: boom")
	f.step(reportID)
	f.step("")
	r.reportErr = nil
	f.step("")
	f.step("")
	if got, want := f.reports(), []string{reportID, reportID, reportID}; !slices.Equal(got, want) {
		t.Fatalf("reported %q, want %q", got, want)
	}
	if r.pane.held != reportID {
		t.Fatalf("herdr holds %q, want %q", r.pane.held, reportID)
	}
	f.stop()
}

// test:window-report-retries-mismatch-slowly (D-688): herdr accepts a report but
// keeps another id: it is logged and sent again at the slow pace.
func TestWindowReportRetriesMismatchSlowly(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.pane = fakePane{held: otherID, stuck: true}
	f := startFollower(r, "-")
	f.step(reportID)
	for range 29 {
		f.step("")
	}
	if got := f.reports(); len(got) != 1 {
		t.Fatalf("reported %d times within 30s of a mismatch, want 1", len(got))
	}
	r.pane.stuck = false
	f.step("")
	f.step("")
	if got := f.reports(); len(got) != 2 || r.pane.held != reportID {
		t.Fatalf("reported %q, herdr holds %q", got, r.pane.held)
	}
	f.stop()
	if log := r.read(r.win("p0-req", "herdr.log")); !strings.Contains(log, otherID) || !strings.Contains(log, reportID) {
		t.Errorf("mismatch not logged with both ids: %q", log)
	}
}

// test:window-report-accepts-unreadable-pane (D-688): when herdr cannot be read
// back, a successful report counts.
func TestWindowReportAcceptsUnreadablePane(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.pane.readErr = errors.New("herdr: no pane get")
	f := startFollower(r, "-")
	f.step(reportID)
	for range 40 {
		f.step("")
	}
	if got := f.reports(); len(got) != 1 {
		t.Fatalf("reported %q, want once", got)
	}
	f.stop()
}

// test:window-report-writes-log-file (D-688): the follower has no terminal, so
// its warnings go to herdr.log in the window's directory: few lines, capped in
// size, nothing read from the conversation.
func TestWindowReportWritesLogFile(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	log := r.win("p0-req", "herdr.log")
	r.write(log, strings.Repeat("old\n", 1<<18)) // already at the 1 MiB cap
	r.write(r.win("p0-req", "state.md"), "private chat text\n")
	f := startFollower(r, "-")
	r.reportErr = errors.New("herdr: boom")
	f.step(reportID)
	for range 59 {
		f.step("")
	}
	got := r.read(log)
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "boom") || !strings.Contains(got, reportID) || strings.Contains(got, "private chat") {
		t.Fatalf("log after 60 failures in a minute: %q", got)
	}
	f.step("")
	if n := strings.Count(r.read(log), "\n"); n != 2 {
		t.Errorf("%d log lines after a minute, want 2", n)
	}
	f.stop()
	if old, err := filepath.Glob(r.win("p0-req", "herdr-*.log")); err != nil || len(old) != 1 {
		t.Errorf("rotated files %q (%v), want 1", old, err)
	}
	if fi, err := os.Stat(log); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("log mode %v %v, want 0600", fi.Mode(), err)
	}
}
