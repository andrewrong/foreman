package deploytest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// crashRig is a service whose program appends a line to a file, logs a reason
// and exits with code 3: every start is one line in Starts, and a keeper over
// it decides (D-479) whether the exit is answered by another start.
type crashRig struct {
	*Rig
	S      *services.Service
	K      *deploy.Keeper
	Starts string
}

// newCrashRig declares the service the way an owner writes it: way is "host"
// or "external"; boot is its boot flag.
func newCrashRig(t *testing.T, way string, boot bool) *crashRig {
	t.Helper()
	r := &crashRig{Rig: New(t), Starts: filepath.Join(t.TempDir(), "starts")}
	run := fmt.Sprintf("echo run >> %s; echo 'boom: disk full' >&2; exit 3", r.Starts)
	r.S = r.Service("crash", func(s *services.Service) { s.Run, s.Boot = []string{"sh", "-c", run}, boot })
	if way == "external" {
		r.S = &services.Service{Name: "crash", Way: "external", Dir: r.S.Dir, Run: []string{"sh", "-c", run}, Boot: boot}
		if err := r.S.Finish(r.Home); err != nil {
			t.Fatal(err)
		}
	} else if err := os.MkdirAll(filepath.Join(r.S.Dir, "current"), 0o755); err != nil { // deployed, so reconcile may run it
		t.Fatal(err)
	}
	r.Sup.Notify = r.Dep.Notify
	m := map[string]*services.Service{"crash": r.S}
	r.K = &deploy.Keeper{Home: r.Home, Clock: r.Clk, Dep: r.Dep, Sup: r.Sup,
		Services: func() (map[string]*services.Service, error) { return m, nil }, Notify: func(string) {}}
	return r
}

func (r *crashRig) runs() int { return strings.Count(Read(r.Starts), "run") }

// down waits (without a clock) until the program has run n times and its
// process has exited.
func (r *crashRig) down(n int) {
	r.T.Helper()
	for range 2_000_000 {
		if r.runs() == n {
			if _, up := r.Sup.Running("crash"); !up {
				return
			}
		}
		runtime.Gosched()
	}
	r.T.Fatalf("never reached %d runs with the process down (runs %d)", n, r.runs())
}

func (r *crashRig) poll() {
	r.T.Helper()
	if err := r.K.Poll(context.Background()); err != nil {
		r.T.Fatal(err)
	}
}

// started is the owner's `foreman start`: the program runs and leaves a pid record.
func (r *crashRig) started(n int) {
	r.T.Helper()
	if err := r.Sup.Start(deploy.Spec(r.S), false); err != nil {
		r.T.Fatal(err)
	}
	r.down(n)
}

// crashLoop polls until the keeper has restarted the service MaxRestarts times,
// each of which exited again; the next poll must give up.
func (r *crashRig) crashLoop(from int) {
	r.T.Helper()
	for i := range supervise.MaxRestarts {
		r.poll()
		r.down(from + i + 1)
	}
}

func (r *crashRig) status() string {
	return deploy.StatusText(r.Home, map[string]*services.Service{"crash": r.S}, "")
}

const gaveUpText = "崩溃过多已停止，等待 owner 处理"

func crashWays() []struct {
	name, way string
	boot      bool
} {
	return []struct {
		name, way string
		boot      bool
	}{{"host", "host", false}, {"external", "external", false}, {"boot-host", "host", true}, {"boot-external", "external", true}}
}

// test:crash-restarts-started-service (D-479): a host or external service the
// owner started and that then crashes comes back at the next keeper poll, boot
// or not, up to the cap of restarts within the window and without a notice.
func TestCrashRestartsStartedService(t *testing.T) {
	t.Parallel()
	for _, c := range crashWays() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newCrashRig(t, c.way, c.boot)
			r.started(1)
			for i := 1; i <= supervise.MaxRestarts; i++ {
				r.poll()
				r.down(i + 1) // the program ran again after the poll, not before
			}
			if n := r.Notices(); n != "" {
				t.Fatalf("restarts within the cap are silent: %s", n)
			}
		})
	}
}

// test:crash-never-run-service-not-started (D-479): a declared service the
// owner never started has no pid record and the keeper does not start it; a
// boot service still starts as before.
func TestCrashNeverRunServiceNotStarted(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"host", "external"} {
		r := newCrashRig(t, way, false)
		for range 3 {
			r.poll()
		}
		if n := r.runs(); n != 0 {
			t.Fatalf("%s: a never-run service was started %d times", way, n)
		}
	}
	boot := newCrashRig(t, "host", true)
	boot.poll()
	boot.down(1)
}

// test:crash-owner-stop-stays-stopped (D-479): after foreman stop a crashed
// non-boot service is not restarted, however often the keeper polls.
func TestCrashOwnerStopStaysStopped(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t, "host", false)
	r.started(1)
	r.Dep.StopService(context.Background(), r.S)
	for range 3 {
		r.poll()
	}
	if n := r.runs(); n != 1 {
		t.Fatalf("an owner-stopped service ran %d times", n)
	}
}

// test:crash-gives-up-after-cap-with-one-notice (D-479): once the cap of
// restarts is used up within the window the keeper leaves the service stopped,
// tells the owner once (exit code and last log line included), and status says
// it gave up.
func TestCrashGivesUpAfterCapWithOneNotice(t *testing.T) {
	t.Parallel()
	for _, c := range crashWays() {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newCrashRig(t, c.way, c.boot)
			r.started(1)
			r.crashLoop(1)
			want := supervise.MaxRestarts + 1
			for range 4 {
				r.poll()
			}
			if r.runs() != want {
				t.Fatalf("runs = %d, want %d: the keeper kept restarting", r.runs(), want)
			}
			n := r.Notices()
			if strings.Count(n, "\n") != 0 || !strings.Contains(n, "服务 crash 连续崩溃") || !strings.Contains(n, "退出码 3") || !strings.Contains(n, "boom: disk full") {
				t.Fatalf("notices: %q", n)
			}
			if st := r.status(); !strings.Contains(st, gaveUpText) {
				t.Fatalf("status: %s", st)
			}
		})
	}
}

// test:crash-counter-resets-after-window (D-479): crashes older than the
// window do not count, so a service that crashed MaxRestarts times and then
// ran quietly for the window is restarted again, without a notice.
func TestCrashCounterResetsAfterWindow(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t, "host", false)
	r.started(1)
	r.crashLoop(1)
	r.Clk.Advance(supervise.Window)
	r.poll()
	r.down(supervise.MaxRestarts + 2)
	if n := r.Notices(); n != "" || strings.Contains(r.status(), gaveUpText) {
		t.Fatalf("gave up on crashes older than the window: %q", n)
	}
}

// test:crash-manual-start-clears-give-up (D-479): foreman start of a service
// the keeper gave up on runs it again, drops the give-up from status, and the
// cap counts afresh.
func TestCrashManualStartClearsGiveUp(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t, "external", false)
	r.started(1)
	r.crashLoop(1)
	r.poll() // gives up
	r.Dep.StartService(context.Background(), r.S)
	r.down(supervise.MaxRestarts + 2)
	if st := r.status(); strings.Contains(st, gaveUpText) {
		t.Fatalf("status still says gave up: %s", st)
	}
	r.crashLoop(supervise.MaxRestarts + 2) // a full cap again, not what was left of the old one
}

// test:crash-give-up-survives-keeper-restart (D-479): the give-up is on disk,
// so a restarted keeper neither restarts the service nor tells the owner again.
func TestCrashGiveUpSurvivesKeeperRestart(t *testing.T) {
	t.Parallel()
	r := newCrashRig(t, "host", true)
	r.started(1)
	r.crashLoop(1)
	r.poll() // gives up
	before := r.Notices()
	r.Sup = &supervise.Supervisor{Clock: r.Clk, Notify: r.Dep.Notify}
	r.K.Sup = r.Sup
	r.poll()
	if r.runs() != supervise.MaxRestarts+1 || r.Notices() != before {
		t.Fatalf("runs %d, notices %q", r.runs(), r.Notices())
	}
}
