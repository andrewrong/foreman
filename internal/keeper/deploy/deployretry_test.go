package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

const dnsDown = "git fetch --prune --tags origin: exit 128: Could not resolve host: github.com"

// retryRig is a deployed service whose source fetch can be switched off: the
// incident was a transient DNS failure at the time of a merge (D-415).
type retryRig struct {
	*rig
	s      *services.Service
	k      *Keeper
	owner  *fakeOwner
	first  string
	calls  atomic.Int64 // fetches attempted
	down   atomic.Bool
	hooked []DeployFailure
	hookEr error
}

func newRetryRig(t *testing.T) *retryRig {
	t.Helper()
	r := &retryRig{rig: newRig(t)}
	r.s = r.service("svc", nil)
	r.dep.Fetch = func(ctx context.Context, repo, dir string) error {
		r.calls.Add(1)
		if r.down.Load() {
			return errors.New(dnsDown)
		}
		return r.localFetch(ctx, repo, dir)
	}
	r.k, r.owner = newKeeper(r.rig, r.s)
	r.hook(r.k)
	r.first = r.commit("ok")
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{r.s}, "", true)); res.Result != ResultOK {
		t.Fatalf("first deploy: %+v", res)
	}
	return r
}

func (r *retryRig) hook(k *Keeper) {
	k.DeployFailed = func(_ context.Context, f DeployFailure) error {
		r.hooked = append(r.hooked, f)
		return r.hookEr
	}
}

// merge enqueues a deploy request for a new commit while the fetch is down.
func (r *retryRig) merge(t *testing.T) string {
	t.Helper()
	r.n++
	f := fmt.Sprintf("m%d.go", r.n)
	sha := r.commit("ok", f)
	r.down.Store(true)
	_ = Enqueue(r.home, Request{ID: "m" + f, Repo: "acme/app", Files: []string{f}})
	r.poll(t, r.k, 0)
	return sha
}

func (r *retryRig) poll(t *testing.T, k *Keeper, adv time.Duration) {
	t.Helper()
	r.clk.Advance(adv)
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// fetches runs one poll after adv and says how many fetches it made.
func (r *retryRig) fetches(t *testing.T, k *Keeper, adv time.Duration) int64 {
	t.Helper()
	before := r.calls.Load()
	r.poll(t, k, adv)
	return r.calls.Load() - before
}

// test:keeper-retries-transient-deploy-failure (D-415): a deploy that failed
// before the switch because the source could not be fetched is tried again
// after 5m, 15m, 1h and then hourly, each try really fetching, and the first
// try that works deploys the merged version and ends the retries.
func TestKeeperRetriesTransientDeployFailure(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	sha := r.merge(t)
	if CurrentSHA(r.s) == sha || !strings.Contains(told(r.owner), "未切换") {
		t.Fatalf("setup: current %s, notices %q", CurrentSHA(r.s), told(r.owner))
	}
	for i, step := range []time.Duration{5 * time.Minute, 15 * time.Minute, time.Hour, time.Hour} {
		if n := r.fetches(t, r.k, step-time.Second); n != 0 {
			t.Fatalf("step %d: retried %s early (%d fetches)", i, step, n)
		}
		if n := r.fetches(t, r.k, time.Second); n == 0 {
			t.Fatalf("step %d: not retried after %s", i, step)
		}
	}
	r.down.Store(false)
	r.poll(t, r.k, time.Hour)
	if CurrentSHA(r.s) != sha {
		t.Fatalf("the merged version was not deployed once the network was back (current %s)", CurrentSHA(r.s))
	}
	if _, ok := readFailure(r.s); ok {
		t.Fatal("the failure state outlived the successful deploy")
	}
	if n := r.fetches(t, r.k, 3*time.Hour); n != 0 {
		t.Fatalf("%d fetches after the deploy succeeded", n)
	}
}

// test:keeper-deploy-retry-survives-restart (D-415): the schedule is on disk;
// a restarted keeper carries on with it, and does not tell the owner again.
func TestKeeperDeployRetrySurvivesRestart(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	sha := r.merge(t)
	k2, _ := newKeeper(r.rig, r.s)
	r.hook(k2)
	if n := r.fetches(t, k2, 4*time.Minute); n != 0 {
		t.Fatalf("%d fetches before the first backoff ended", n)
	}
	if n := r.fetches(t, k2, time.Minute); n == 0 {
		t.Fatal("a restarted keeper forgot the retry")
	}
	r.down.Store(false)
	r.poll(t, k2, 15*time.Minute)
	if CurrentSHA(r.s) != sha {
		t.Fatalf("not deployed after the restart (current %s)", CurrentSHA(r.s))
	}
}

// test:keeper-deploy-retry-superseded (D-415): a newer deploy of the service
// ends the retry of the older one; so does a retry that finds the service
// already at the target.
func TestKeeperDeployRetrySuperseded(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.merge(t)
	r.down.Store(false)
	next := r.commit("ok", "newer.go")
	_ = Enqueue(r.home, Request{ID: "newer", Repo: "acme/app", Files: []string{"newer.go"}})
	r.poll(t, r.k, 0)
	if CurrentSHA(r.s) != next {
		t.Fatalf("newer deploy did not go out (current %s)", CurrentSHA(r.s))
	}
	if _, ok := readFailure(r.s); ok {
		t.Fatal("the older failure is still scheduled")
	}
	if n := r.fetches(t, r.k, 5*time.Hour); n != 0 {
		t.Fatalf("%d retries after a newer deploy", n)
	}

	// the service reached the target some other way: the retry finds nothing to do and ends
	r.merge(t)
	r.down.Store(false)
	if res := one(t, r.dep.Deploy(context.Background(), []*services.Service{r.s}, "", true)); res.Result != ResultOK {
		t.Fatalf("manual deploy: %+v", res)
	}
	r.poll(t, r.k, 5*time.Minute)
	if _, ok := readFailure(r.s); ok {
		t.Fatal("a retry that found the service up to date left the failure scheduled")
	}
}

// test:keeper-deploy-retry-permanent-not-retried (D-415): a failure that
// retrying cannot fix (the build) is not retried; the owner gets the exact
// command, and the main/project window hook fires at once.
func TestKeeperDeployRetryPermanentNotRetried(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.s.Build = []string{"sh", "-c", "echo broken >&2; exit 2"}
	r.commit("ok", "bad.go")
	_ = Enqueue(r.home, Request{ID: "bad", Repo: "acme/app", Files: []string{"bad.go"}})
	r.poll(t, r.k, 0)
	built := r.builds()
	r.poll(t, r.k, 5*time.Minute)
	r.poll(t, r.k, 2*time.Hour)
	if r.builds() != built {
		t.Fatalf("a failing build was retried (%d builds, was %d)", r.builds(), built)
	}
	if !strings.Contains(told(r.owner), "foreman deploy svc") {
		t.Fatalf("the notice has no command: %q", told(r.owner))
	}
	if len(r.hooked) != 1 || !r.hooked[0].Permanent || r.hooked[0].Command != "foreman deploy svc" || r.hooked[0].Service != "svc" ||
		r.hooked[0].Repo != "acme/app" || !strings.Contains(r.hooked[0].Reason, "broken") {
		t.Fatalf("hook: %+v", r.hooked)
	}
}

// test:keeper-deploy-retry-bounded (D-415): retries stop 24h after the first
// failure with one last notice that names the command.
func TestKeeperDeployRetryBounded(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.merge(t)
	for range 30 {
		r.poll(t, r.k, time.Hour)
	}
	if n := r.fetches(t, r.k, 5*time.Hour); n != 0 {
		t.Fatalf("still retrying after the bound (%d fetches)", n)
	}
	if got := strings.Count(told(r.owner), "不再自动重试"); got != 1 || !strings.Contains(told(r.owner), "foreman deploy svc") {
		t.Fatalf("give-up notice x%d: %q", got, told(r.owner))
	}
	if st := StatusText(r.home, map[string]*services.Service{"svc": r.s}); !strings.Contains(st, "部署失败") {
		t.Fatalf("a given-up failure vanished from status: %s", st)
	}
}

// test:keeper-deploy-failure-escalates-once (D-415): after the third failed
// try the owner windows are told through the hook, once: a restart does not
// repeat it, and a hook that failed is tried again at the next poll.
func TestKeeperDeployFailureEscalatesOnce(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	r.merge(t)
	r.poll(t, r.k, 5*time.Minute)
	if len(r.hooked) != 0 {
		t.Fatalf("escalated after two failures: %+v", r.hooked)
	}
	r.hookEr = errors.New("foremand is not running")
	r.poll(t, r.k, 15*time.Minute)
	if len(r.hooked) != 1 {
		t.Fatalf("not escalated after three failures: %+v", r.hooked)
	}
	f := r.hooked[0]
	if f.Attempts != 3 || f.Permanent || f.Command != "foreman deploy svc" || !strings.Contains(f.Reason, "Could not resolve host") || f.Since.IsZero() {
		t.Fatalf("escalation: %+v", f)
	}
	r.hookEr = nil
	r.poll(t, r.k, time.Second) // the hook failed: tried again without waiting for the next retry
	if len(r.hooked) != 2 {
		t.Fatalf("a failed hook call was not repeated: %d calls", len(r.hooked))
	}
	r.poll(t, r.k, time.Second)
	k2, _ := newKeeper(r.rig, r.s)
	r.hook(k2)
	r.poll(t, k2, time.Hour)
	r.poll(t, k2, time.Hour)
	if len(r.hooked) != 2 {
		t.Fatalf("escalated again: %d calls", len(r.hooked))
	}
}

// test:keeper-status-failed-deploy (D-415): a service that kept its old
// version after a failed deploy is "运行中（旧版本）" with the time and reason
// of the failure, and never "部署进行中".
func TestKeeperStatusFailedDeploy(t *testing.T) {
	t.Parallel()
	r := newRetryRig(t)
	m := map[string]*services.Service{"svc": r.s}
	r.merge(t)
	st := StatusText(r.home, m)
	ln := line(st, "svc")
	for _, want := range []string{"运行中（旧版本）", "部署失败 " + r.clk.Now().Local().Format("01-02 15:04"), "Could not resolve host"} {
		if !strings.Contains(ln, want) {
			t.Fatalf("missing %q in %q", want, ln)
		}
	}
	if strings.Contains(ln, "部署进行中") || strings.Contains(ln, "已停止") {
		t.Fatalf("stale state in %q", ln)
	}
	// a history file with no records (opened by an earlier switch) must not read as a deploy in progress
	_ = os.Remove(recordPath(r.s))
	openHistory(r.s)
	if ln := line(StatusText(r.home, m), "svc"); strings.Contains(ln, "部署进行中") {
		t.Fatalf("stale deploy in progress: %q", ln)
	}
	// the retry that works clears the failure from status
	r.down.Store(false)
	r.poll(t, r.k, 5*time.Minute)
	if ln := line(StatusText(r.home, m), "svc"); strings.Contains(ln, "部署失败") || strings.Contains(ln, "旧版本") {
		t.Fatalf("status after the deploy: %q", ln)
	}
}
