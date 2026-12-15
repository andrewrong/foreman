package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// waitRig drives one auto-deploy service through Keeper.Poll: busy is switched
// by a flag file its busy_check looks at, CI by the fake owner.
type waitRig struct {
	*rig
	k    *Keeper
	o    *fakeOwner
	s    *services.Service
	head string
	flag string
}

func newWaitRig(t *testing.T, edit func(*services.Service)) *waitRig {
	t.Helper()
	r := newRig(t)
	flag := filepath.Join(t.TempDir(), "busy")
	s := r.service("svc", func(s *services.Service) {
		s.BusyCheck = []string{"sh", "-c", "test ! -e '" + flag + "' || exit 75"}
		s.Ref = "main"
		if edit != nil {
			edit(s)
		}
	})
	w := &waitRig{rig: r, s: s, flag: flag, head: r.commit("ok")}
	w.k, w.o = newKeeper(r, s)
	_ = Enqueue(r.home, Request{ID: "m1", Repo: "acme/app", Files: []string{"main.go"}})
	return w
}

func (w *waitRig) busy(on bool) {
	w.t.Helper()
	if !on {
		_ = os.Remove(w.flag)
		return
	}
	testkit.WriteFile(w.t, w.flag, "")
}

// after moves the clock by d and polls once.
func (w *waitRig) after(d time.Duration) {
	w.t.Helper()
	w.clk.Advance(d)
	if err := w.k.Poll(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *waitRig) waiting(when string) {
	w.t.Helper()
	if _, ok := readPending(w.s); !ok || CurrentSHA(w.s) != "" || strings.Contains(told(w.o), "不再自动重试") {
		w.t.Fatalf("%s: not waiting any more (current %q): %q", when, CurrentSHA(w.s), told(w.o))
	}
}

func (w *waitRig) deployed(notice string) {
	w.t.Helper()
	if CurrentSHA(w.s) != w.head || !strings.Contains(told(w.o), notice) {
		w.t.Fatalf("want deployed with %q (current %q): %q", notice, CurrentSHA(w.s), told(w.o))
	}
}

func (w *waitRig) abandoned(notice string) {
	w.t.Helper()
	if _, ok := readPending(w.s); ok || CurrentSHA(w.s) != "" || !strings.Contains(told(w.o), notice) {
		w.t.Fatalf("want abandoned with %q (current %q): %q", notice, CurrentSHA(w.s), told(w.o))
	}
}

// test:keeper-busy-limit-from-busy-start (D-370): hours of waiting for CI do
// not use up busy_max; it counts from when the service was first busy.
func TestKeeperBusyLimitFromBusyStart(t *testing.T) {
	t.Parallel()
	w := newWaitRig(t, nil)
	w.o.ci = "pending"
	w.after(0)
	w.after(3 * time.Hour)
	w.o.ci = "green"
	w.busy(true)
	w.after(time.Minute)
	w.waiting("first busy result after a long CI wait")
	w.after(time.Minute)
	w.waiting("one minute into the busy wait")
	w.after(58 * time.Minute)
	w.waiting("59 minutes into the busy wait")
	w.after(time.Minute)
	w.deployed("忙了 1 小时，按上限照常部署")
}

// test:keeper-ci-limit-after-busy (D-370): a CI wait that follows a busy wait
// has the CI limit, not busy_max, and the notice says how long the new version
// really waited.
func TestKeeperCiLimitAfterBusy(t *testing.T) {
	t.Parallel()
	w := newWaitRig(t, nil)
	w.busy(true)
	w.after(0)
	w.busy(false)
	w.o.ci = "pending"
	w.after(30 * time.Minute)
	w.after(2 * time.Hour)
	w.waiting("two hours of CI wait after a busy wait")
	w.after(4 * time.Hour)
	w.waiting("CI wait at its limit")
	w.after(time.Minute)
	w.abandoned("等了 391 分钟 仍没能部署（")
}

// test:keeper-alternating-waits-bounded (D-370): busy periods between CI waits
// neither restart nor end the CI limit; it ends 6h after the first CI wait,
// across a keeper restart too.
func TestKeeperAlternatingWaitsBounded(t *testing.T) {
	t.Parallel()
	w := newWaitRig(t, nil)
	w.o.ci = "pending"
	w.after(0)
	for i := range 6 {
		w.busy(true)
		w.after(30 * time.Minute)
		w.waiting("busy period")
		w.busy(false)
		if i == 3 { // the keeper re-execs: only pending.json is left
			w.k.pend, w.k.Dep.busyWaits = nil, nil
			w.k.loadPending([]*services.Service{w.s})
		}
		w.after(30 * time.Minute)
		w.waiting("CI period")
	}
	w.after(time.Minute)
	w.abandoned("等了 361 分钟 仍没能部署（")
}

// test:keeper-ci-limit-after-window (D-370): a long wait for the deploy window
// does not use up the CI limit.
func TestKeeperCiLimitAfterWindow(t *testing.T) {
	t.Parallel()
	// The rig starts at 12:00 UTC.
	w := newWaitRig(t, func(s *services.Service) { s.DeployWindow, s.DeployZone = "22:00-06:00", "UTC" })
	w.o.ci = "pending"
	w.after(0)
	w.after(10 * time.Hour) // 22:00, the window opens and CI is asked
	w.after(time.Minute)
	w.waiting("CI wait after a ten hour window wait")
	w.o.ci = "green"
	w.after(time.Minute)
	w.deployed("已上线")
}

// test:keeper-busy-wait-never-abandoned (D-370): a retry that comes late (the
// keeper was busy with other work) still deploys, and the notice reports the
// real waited time.
func TestKeeperBusyWaitNeverAbandoned(t *testing.T) {
	t.Parallel()
	w := newWaitRig(t, nil)
	w.busy(true)
	w.after(0)
	w.after(90 * time.Minute)
	w.deployed("忙了 90 分钟，按上限照常部署")
}
