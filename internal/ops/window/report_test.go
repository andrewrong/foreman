package window

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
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

func wantReport(id string) []string {
	return []string{"pane", "report-agent-session", reportPane, "--source", "herdr:claude", "--agent", "claude", "--agent-session-id", id}
}

// test:window-reports-new-session-to-herdr (D-419)
func TestWindowReportsNewSessionToHerdr(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	if r.herdr("pane", "report-agent-session") != nil {
		t.Fatal("reported before a session exists")
	}
	if len(r.started) != 1 {
		t.Fatalf("started %d processes, want the watcher: %+v", len(r.started), r.started)
	}
	w := r.started[0]
	if want := []string{r.exe, "window", "_report", "p0-req", reportPane, "-"}; !slices.Equal(w.argv, want) {
		t.Fatalf("watcher argv %q, want %q", w.argv, want)
	}
	for _, kv := range []string{"HERDR_PANE_ID=" + reportPane, "HERDR_SOCKET_PATH=/x/herdr.sock", "FOREMAN_HOME=" + r.home} {
		if !slices.Contains(w.env, kv) {
			t.Errorf("watcher runs outside the sandbox and needs %s: %q", kv, w.env)
		}
	}

	// The watcher waits for the SessionStart hook's record, then reports once.
	done := make(chan int)
	go func() { done <- r.run("_report", "p0-req", reportPane, "-") }()
	r.clk.BlockUntil(1)
	r.write(r.win("p0-req", "session"), reportID+"\n") // what _record writes
	r.clk.Advance(time.Second)
	if code := <-done; code != 0 {
		t.Fatalf("_report exit %d: %s", code, r.errOut.String())
	}
	if got := r.herdr("pane", "report-agent-session"); !slices.Equal(got, wantReport(reportID)) {
		t.Fatalf("herdr call %q, want %q", got, wantReport(reportID))
	}
}

// test:window-report-ignores-previous-session (D-419): a recorded id from an
// earlier run is not the new session's.
func TestWindowReportIgnoresPreviousSession(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.ok("_exec", "p0-req")
	if want := []string{r.exe, "window", "_report", "p0-req", reportPane, reportID}; !slices.Equal(r.started[0].argv, want) {
		t.Fatalf("watcher argv %q, want %q", r.started[0].argv, want)
	}
	done := make(chan int)
	go func() { done <- r.run("_report", "p0-req", reportPane, reportID) }()
	r.clk.BlockUntil(1)
	r.clk.Advance(3 * time.Minute) // the old id never counts; the wait is bounded
	if code := <-done; code != 0 || r.herdr("pane", "report-agent-session") != nil || !strings.Contains(r.errOut.String(), "p0-req") {
		t.Fatalf("exit %d, calls %q, stderr %q", code, r.herdrCalls, r.errOut.String())
	}
}

// test:window-reports-resumed-session-to-herdr (D-419)
func TestWindowReportsResumedSessionToHerdr(t *testing.T) {
	r := newRig(t)
	inHerdr(r)
	r.ok("add", "p0-req")
	r.write(r.win("p0-req", "session"), reportID+"\n")
	r.ok("_exec", "p0-req", "-c")
	if got := r.herdr("pane", "report-agent-session"); !slices.Equal(got, wantReport(reportID)) {
		t.Fatalf("herdr call %q, want %q", got, wantReport(reportID))
	}
	if r.flag("--resume") != reportID || len(r.started) != 0 {
		t.Errorf("resume argv %q, watchers %+v", r.argv, r.started)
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
	r.startErr = errors.New("no fork")
	r.ok("_exec", "p0-req")
	if r.argv == nil || !strings.Contains(r.errOut.String(), "no fork") {
		t.Errorf("new window with a failing watcher: argv %q, stderr %q", r.argv, r.errOut.String())
	}
	r.startErr = nil
	// The watcher ends quietly (exit 0) when the report fails.
	if code := r.run("_report", "p0-req", reportPane, "-"); code != 0 || !strings.Contains(r.errOut.String(), "boom") {
		t.Errorf("_report exit %d, stderr %q", code, r.errOut.String())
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
