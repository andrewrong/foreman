package check

import (
	"context"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

func (w *world) healthReq(head string, cmds ...[]string) HealthRequest {
	return HealthRequest{RunID: "health-p", Head: head, RunDir: filepath.Join(w.root, "health"), Commands: cmds}
}

func (w *world) fetchHead() string {
	w.t.Helper()
	head, err := w.integ.FetchFromSession(context.Background(), w.sess.Dir, w.sess.Branch, integrate.StepRefPrefix+"steps/h")
	if err != nil {
		w.t.Fatal(err)
	}
	return head
}

// D-104 ①: the health check runs the project l0 on a clean checkout of the
// given head with {affected_go_packages} meaning the whole project, and
// reports the failing command.
func TestHealthCheckRunsWholeProject(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	cmd := []string{"go", "test", AffectedPlaceholder}
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	good := w.fetchHead()
	h, err := RunHealth(ctx, w.env, w.healthReq(good, cmd))
	if err != nil || !h.OK || h.Head != good {
		t.Fatalf("health %+v err %v, want ok at %s", h, err, good)
	}

	w.commit(map[string]string{"sum.go": sumGo("a - b")})
	bad := w.fetchHead()
	h, err = RunHealth(ctx, w.env, w.healthReq(bad, cmd))
	if err != nil || h.OK || h.Head != bad {
		t.Fatalf("health %+v err %v, want failure at %s", h, err, bad)
	}
	if got := strings.Join(h.Command, " "); got != "go test ./..." {
		t.Errorf("failed command %q, want the placeholder expanded to ./...", got)
	}
	if !strings.Contains(h.LogTail, "Sum(1, 2) != 3") {
		t.Errorf("log tail %q lacks the failure", h.LogTail)
	}
}

// D-104 ①: the commands run at low priority (nice +10 over the daemon's own).
func TestHealthCheckRunsAtLowPriority(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	out, err := exec.Command("/usr/bin/nice").Output()
	if err != nil {
		t.Skipf("nice not usable: %v", err)
	}
	base, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatal(err)
	}
	want := min(base+10, 19)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	// Prints its own niceness, then fails so that the log comes back.
	h, err := RunHealth(context.Background(), w.env, w.healthReq(w.fetchHead(), []string{"sh", "-c", "nice; exit 1"}))
	if err != nil || h.OK {
		t.Fatalf("health %+v err %v, want a failure carrying the log", h, err)
	}
	if !slices.Contains(strings.Split(h.LogTail, "\n"), strconv.Itoa(want)) { // the tail may end without a newline (Linux CI)
		t.Errorf("log %q does not show niceness %d", h.LogTail, want)
	}
}

// A command that cannot be started is an unhealthy verdict naming it, not an error.
func TestHealthCheckCommandThatCannotStartIsUnhealthy(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	h, err := RunHealth(context.Background(), w.env, w.healthReq(w.fetchHead(), []string{filepath.Join(w.root, "no-such-binary")}))
	if err != nil || h.OK || len(h.Command) == 0 || h.LogTail == "" {
		t.Fatalf("health %+v err %v, want unhealthy naming the command", h, err)
	}
}

// D-105 1: an environment signature classifies only the failing command's own
// output. A warning printed by an earlier command that succeeded (npm install's
// "EPERM: operation not permitted") must not turn a later plain test failure
// into an environment failure that feeds the breaker (D-110).
func TestEnvClassUsesFailingCommandOutputOnly(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	head := w.fetchHead()
	install := []string{"sh", "-c", "echo 'npm warn tar TAR_ENTRY_ERROR EPERM: operation not permitted'"}

	h, err := RunHealth(context.Background(), w.env, w.healthReq(head, install,
		[]string{"sh", "-c", "echo 'FAIL: 6 tests failing, spawn ENOENT'; exit 1"}))
	if err != nil || h.OK {
		t.Fatalf("health %+v err %v, want a failure", h, err)
	}
	if h.Env {
		t.Errorf("Env = true (detail %q): an earlier command's warning classified a plain test failure as environment", h.Detail)
	}
	if !strings.Contains(h.LogTail, "operation not permitted") || !strings.Contains(h.LogTail, "spawn ENOENT") {
		t.Errorf("log tail %q must keep the whole log for display", h.LogTail)
	}

	h, err = RunHealth(context.Background(), w.env, w.healthReq(head, install,
		[]string{"sh", "-c", "echo 'open x: operation not permitted'; exit 1"}))
	if err != nil || h.OK || !h.Env || !strings.HasPrefix(h.Detail, EnvDetailPrefix) {
		t.Fatalf("health %+v err %v, want an environment failure when the failing command prints the signature", h, err)
	}
}
