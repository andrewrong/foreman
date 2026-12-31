package failure

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/probe"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// probeRig is a SandboxProbe over real stores, on a fake clock at 08:00.
type probeRig struct {
	t      *testing.T
	p      SandboxProbe
	st     *sqlite.Stores
	clk    *clock.Fake
	srt    string
	sysv   string
	failed map[bool]string // by sysv build: the detail of a failing check
	builds []bool          // the builds probed, in order
}

func newProbeRig(t *testing.T) *probeRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2027, 1, 1, 8, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	// Any existing file resolves; the scripted probe below starts nothing.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r := &probeRig{t: t, st: st, clk: clk, srt: self, failed: map[bool]string{}}
	r.p.probe = func(_ context.Context, _ launch.Launcher, sysv bool) (probe.Report, error) {
		r.builds = append(r.builds, sysv)
		res := probe.Result{Name: probe.CheckPortDeny, Status: probe.Pass}
		if d := r.failed[sysv]; d != "" {
			res.Status, res.Detail = probe.Fail, d
		}
		return probe.Report{Results: []probe.Result{res}}, nil
	}
	return r
}

// tick is one round of the daemon loop, waited for.
func (r *probeRig) tick(ctx context.Context) {
	r.t.Helper()
	var wg sync.WaitGroup
	r.p.Tick(ctx, "10:00", r.srt, r.sysv, "", r.st, r.clk, &wg)
	wg.Wait()
}

func (r *probeRig) status() string { return strings.Join(r.p.Lines(r.st.Global), "\n") }

// alerts are what the notifier would push to the owner.
func (r *probeRig) alerts() []string {
	r.t.Helper()
	ns, err := ask.Store{DB: r.st.Work, Clock: r.clk}.Notices(context.Background())
	if err != nil {
		r.t.Fatal(err)
	}
	var out []string
	for _, n := range ns {
		out = append(out, n.Msg)
	}
	return out
}

// test:sandbox-probe-daily-alerts-once-per-change (D-719)
func TestSandboxProbeDailyAlertsOncePerChange(t *testing.T) {
	t.Parallel()
	r := newProbeRig(t)
	ctx := context.Background()
	r.failed[false] = "沙箱内仍能连上"
	r.tick(ctx) // 08:00: not due
	if len(r.builds) != 0 || !strings.Contains(r.status(), "尚未运行") {
		t.Fatalf("ran before its time: %v %q", r.builds, r.status())
	}
	r.clk.Advance(2 * time.Hour)
	r.tick(ctx)
	r.tick(ctx) // once a day
	if len(r.builds) != 1 || !strings.Contains(r.status(), "失败") || !strings.Contains(r.status(), "沙箱内仍能连上") {
		t.Fatalf("builds %v, status %q", r.builds, r.status())
	}
	if a := r.alerts(); len(a) != 1 || !strings.Contains(a[0], "沙箱探测未通过") || !strings.Contains(a[0], "沙箱内仍能连上") {
		t.Fatalf("alerts = %q", a)
	}
	day := func(detail string, alerts int, status string) {
		t.Helper()
		r.failed[false] = detail
		r.clk.Advance(24 * time.Hour)
		r.tick(ctx)
		if got := r.alerts(); len(got) != alerts || !strings.Contains(r.status(), status) {
			t.Errorf("%q: status %q, alerts %q", detail, r.status(), got)
		}
	}
	day("沙箱内仍能连上", 1, "失败") // no change
	day("", 1, "通过")        // recovery clears it
	if strings.Contains(r.status(), "沙箱内仍能连上") {
		t.Errorf("the old failure stays: %q", r.status())
	}
	day("又坏了", 2, "失败")
}

// test:sandbox-probe-daily-covers-both-srt-builds (D-719)
func TestSandboxProbeDailyCoversBothSrtBuilds(t *testing.T) {
	t.Parallel()
	r := newProbeRig(t)
	r.sysv, r.failed[true] = r.srt, "读到了不该读的"
	r.clk.Advance(2 * time.Hour)
	r.tick(context.Background())
	if !slices.Equal(r.builds, []bool{false, true}) || !strings.Contains(r.status(), "SysV srt 的 "+probe.CheckPortDeny) {
		t.Errorf("builds %v, status %q", r.builds, r.status())
	}
}

// A probe that cannot run fails with its reason.
// test:sandbox-probe-daily-cannot-run-fails (D-719)
func TestSandboxProbeDailyCannotRunFails(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		srt, want string
		err       error
	}{
		"no srt configured": {srt: "-", want: "未配置 sandbox.srt_path"},
		"srt is missing":    {srt: "/no/such/srt", want: "/no/such/srt"},
		"the probe errors":  {want: "建不了目录", err: errors.New("建不了目录")},
	} {
		r := newProbeRig(t)
		switch tc.srt {
		case "-":
			r.srt = ""
		case "":
			r.p.probe = func(context.Context, launch.Launcher, bool) (probe.Report, error) { return probe.Report{}, tc.err }
		default:
			r.srt = tc.srt
		}
		r.clk.Advance(2 * time.Hour)
		r.tick(context.Background())
		if a := r.alerts(); len(a) != 1 || !strings.Contains(a[0], tc.want) || !strings.Contains(r.status(), "失败") {
			t.Errorf("%s: status %q, alerts %q", name, r.status(), a)
		}
	}
}

// The run has a time limit; a daemon that stops records nothing.
// test:sandbox-probe-daily-is-bounded (D-719)
func TestSandboxProbeDailyIsBounded(t *testing.T) {
	t.Parallel()
	for name, stop := range map[string]bool{"limit": false, "shutdown": true} {
		r := newProbeRig(t)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		started := make(chan struct{})
		r.p.probe = func(run context.Context, _ launch.Launcher, _ bool) (probe.Report, error) {
			close(started)
			<-run.Done()
			return probe.Report{}, run.Err()
		}
		r.clk.Advance(2 * time.Hour)
		var wg sync.WaitGroup
		r.p.Tick(ctx, "10:00", r.srt, "", "", r.st, r.clk, &wg)
		idle := make(chan struct{})
		go func() { wg.Wait(); close(idle) }()
		select {
		case <-started:
		case <-idle:
			t.Fatalf("%s: nothing ran", name)
		}
		if stop {
			cancel()
		} else {
			r.clk.Advance(sandboxProbeLimit)
		}
		wg.Wait()
		if stop {
			if a := r.alerts(); len(a) != 0 || !strings.Contains(r.status(), "尚未运行") {
				t.Errorf("%s: status %q, alerts %q", name, r.status(), a)
			}
		} else if a := r.alerts(); len(a) != 1 || !strings.Contains(a[0], "没有在 5m0s 内完成") {
			t.Errorf("%s: status %q, alerts %q", name, r.status(), a)
		}
	}
}

// Under a real srt, both builds pass and the run leaves nothing on disk.
// test:sandbox-probe-daily-real-srt (D-719)
func TestSandboxProbeDailyRealSrt(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT or FOREMAN_TEST_NODE_DIR not set")
	}
	r := newProbeRig(t)
	r.p.probe, r.p.root = nil, testkit.ShortDir(t, "fmsp")
	r.clk.Advance(2 * time.Hour)
	var wg sync.WaitGroup
	sysv := os.Getenv("FOREMAN_TEST_SRT_SYSV")
	r.p.Tick(context.Background(), "10:00", srt, sysv, node, r.st, r.clk, &wg)
	wg.Wait()
	if !strings.Contains(r.status(), "通过") || len(r.alerts()) != 0 {
		t.Errorf("status %q, alerts %q", r.status(), r.alerts())
	}
	if left, err := os.ReadDir(r.p.root); err != nil || len(left) != 0 {
		t.Errorf("left behind: %v %v", left, err)
	}
}
