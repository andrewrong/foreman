package retry

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

func dnsDown() Outcome {
	return Outcome{Failed: true, Transient: true, Reason: "git fetch: exit 128: Could not resolve host: github.com", To: "abc"}
}

// rig is a service whose deploys keep failing, driven through a Tracker whose
// Redeploy is a deploy that fails again (the keeper's real one is covered in
// the deploy package).
type rig struct {
	clk    *clock.Fake
	s      *services.Service
	tries  int
	told   []Report
	tellEr error
	said   []string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	return &rig{clk: clock.NewFake(time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC)),
		s: &services.Service{Name: "svc", Repo: "acme/app", Dir: t.TempDir()}}
}

// tracker is a keeper process: nothing is shared between two of them but the disk.
func (r *rig) tracker() *Tracker {
	tr := &Tracker{Clock: r.clk,
		Notify: func(f string, a ...any) { r.said = append(r.said, fmt.Sprintf(f, a...)) },
		Tell:   func(_ context.Context, f Report) error { r.told = append(r.told, f); return r.tellEr }}
	tr.Redeploy = func(ctx context.Context, s *services.Service) { r.tries++; tr.Track(ctx, s, dnsDown()) }
	return tr
}

func (r *rig) poll(tr *Tracker, adv time.Duration) int {
	r.clk.Advance(adv)
	before := r.tries
	tr.Poll(context.Background(), map[string]*services.Service{"svc": r.s})
	return r.tries - before
}

// test:keeper-deploy-retry-survives-restart (D-415): the schedule is on disk;
// a restarted keeper carries on with it, and does not tell the owner again.
func TestKeeperDeployRetrySurvivesRestart(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	r.tracker().Track(context.Background(), r.s, dnsDown())
	k2 := r.tracker()
	if n := r.poll(k2, 4*time.Minute); n != 0 {
		t.Fatalf("%d retries before the first backoff ended", n)
	}
	if n := r.poll(k2, time.Minute); n != 1 {
		t.Fatalf("a restarted keeper made %d retries when the backoff ended", n)
	}
	if Text(r.s) == "" || !Pending(r.s) {
		t.Fatal("the failure is not on record")
	}
	r.tracker().Track(context.Background(), r.s, Outcome{}) // deployed
	if Pending(r.s) || Text(r.s) != "" {
		t.Fatal("the failure outlived a successful deploy")
	}
	if n := r.poll(k2, 5*time.Hour); n != 0 {
		t.Fatalf("%d retries after the deploy", n)
	}
}

// test:keeper-deploy-retry-bounded (D-415): retries stop 24h after the first
// failure with one last notice that names the command, and the failure stays
// in status.
func TestKeeperDeployRetryBounded(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tr := r.tracker()
	tr.Track(context.Background(), r.s, dnsDown())
	for range 30 {
		r.poll(tr, time.Hour)
	}
	if n := r.poll(tr, 5*time.Hour); n != 0 {
		t.Fatalf("still retrying after the bound (%d tries)", n)
	}
	all := strings.Join(r.said, "\n")
	if got := strings.Count(all, "不再自动重试"); got != 1 || !strings.Contains(all, "foreman deploy svc") {
		t.Fatalf("give-up notice x%d: %q", got, all)
	}
	if !strings.Contains(Text(r.s), "部署失败") || !strings.Contains(Text(r.s), "已不再自动重试") {
		t.Fatalf("a given-up failure vanished from status: %q", Text(r.s))
	}
	if r.tries < 6 || r.tries > 24 {
		t.Fatalf("%d retries in 24h", r.tries)
	}
}

// test:keeper-deploy-failure-escalates-once (D-415): after the third failed
// try the owner windows are told through Tell, once: a restart does not repeat
// it, and a Tell that failed is tried again at the next poll.
func TestKeeperDeployFailureEscalatesOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tr := r.tracker()
	tr.Track(context.Background(), r.s, dnsDown())
	r.poll(tr, 5*time.Minute)
	if len(r.told) != 0 {
		t.Fatalf("escalated after two failures: %+v", r.told)
	}
	r.tellEr = errors.New("foremand is not running")
	r.poll(tr, 15*time.Minute)
	if len(r.told) != 1 {
		t.Fatalf("not escalated after three failures: %+v", r.told)
	}
	f := r.told[0]
	if f.Attempts != 3 || f.Permanent || f.Command != "foreman deploy svc" || f.Repo != "acme/app" || !strings.Contains(f.Reason, "Could not resolve host") || f.Since.IsZero() {
		t.Fatalf("escalation: %+v", f)
	}
	r.tellEr = nil
	r.poll(tr, time.Second) // the call failed: made again without waiting for the next retry
	if len(r.told) != 2 {
		t.Fatalf("a failed Tell was not repeated: %d calls", len(r.told))
	}
	r.poll(tr, time.Second)
	k2 := r.tracker()
	r.poll(k2, time.Hour)
	r.poll(k2, time.Hour)
	if len(r.told) != 2 {
		t.Fatalf("escalated again: %d calls", len(r.told))
	}
}

// A failure that retrying cannot fix is told at once and never retried.
func TestPermanentFailureIsTold(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	tr := r.tracker()
	tr.Track(context.Background(), r.s, Outcome{Failed: true, Reason: "build: exit 2"})
	if n := r.poll(tr, 3*time.Hour); n != 0 {
		t.Fatalf("a permanent failure was retried %d times", n)
	}
	if len(r.told) != 1 || !r.told[0].Permanent {
		t.Fatalf("told: %+v", r.told)
	}
	if !strings.Contains(Text(r.s), "不会自动重试，修复后执行：foreman deploy svc") {
		t.Fatalf("status: %q", Text(r.s))
	}
}
