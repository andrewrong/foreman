package deploy

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// test:restart-drains-then-restarts-same-version (D-161): a restart request in
// the inbox drives the deploy drain path: drain is sent, the process is
// replaced only once the service reports ready, nothing is built, the version
// stays, health is checked, the service is resumed and the restart recorded.
func TestRestartDrainsThenRestartsSameVersion(t *testing.T) {
	t.Parallel()
	r, s, svc, v1 := drainRig(t)
	k, owner := newKeeper(r, s)
	builds := r.builds()
	pid0, _ := r.sup.Running(s.Name)
	var pidWhileWaiting []int
	var polls int
	r.dep.Wait = func(context.Context, time.Duration) error {
		polls++
		pid, _ := r.sup.Running(s.Name)
		pidWhileWaiting = append(pidWhileWaiting, pid)
		if polls == 2 {
			svc.set(func(f *fakeSvc) { f.ready = true })
		}
		return nil
	}
	if err := Enqueue(r.home, Request{Service: s.Name, Manual: true, Restart: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(pidWhileWaiting) < 2 {
		t.Fatalf("keeper did not wait for the drain: %d polls", len(pidWhileWaiting))
	}
	for _, p := range pidWhileWaiting[:2] {
		if p != pid0 {
			t.Fatalf("process replaced while the service was still draining (pid %d, was %d)", p, pid0)
		}
	}
	if pid, up := r.sup.Running(s.Name); !up || pid == pid0 {
		t.Fatalf("service not restarted (up %v, pid %d, was %d)", up, pid, pid0)
	}
	if CurrentSHA(s) != v1 || r.builds() != builds {
		t.Fatalf("a restart keeps the version and builds nothing: current %s, builds %d -> %d", CurrentSHA(s), builds, r.builds())
	}
	if drains, resumes, draining := svc.counts(); drains != 1 || resumes != 1 || draining {
		t.Fatalf("drains %d resumes %d draining %v", drains, resumes, draining)
	}
	recs := Records(s)
	if last := recs[len(recs)-1]; last.Result != ResultOK || last.From != v1 || last.To != v1 {
		t.Fatalf("deploy.jsonl last record: %+v", last)
	}
	if got := strings.Join(owner.notices, "\n"); !strings.Contains(got, "已重启") {
		t.Fatalf("owner notices: %q", got)
	}
}

// test:restart-gives-up-at-drain-deadline (D-161): a service that never gets
// ready is left running untouched at the drain deadline, resumed, and the
// owner is told; an unhealthy restart is reported and the service resumed.
func TestRestartGivesUpAtDrainDeadline(t *testing.T) {
	t.Parallel()
	r, s, svc, _ := drainRig(t)
	pid0, _ := r.sup.Running(s.Name)
	r.dep.Wait = func(_ context.Context, d time.Duration) error { r.clk.Advance(d); return nil }
	res := r.dep.Restart(context.Background(), s)
	if res.Result != ResultFailed {
		t.Fatalf("result %+v", res)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid != pid0 {
		t.Fatalf("a restart that gave up must leave the process alone (up %v, pid %d, was %d)", up, pid, pid0)
	}
	if _, resumes, draining := svc.counts(); resumes != 1 || draining {
		t.Fatalf("resumes %d draining %v", resumes, draining)
	}
	if n := r.notices(); !strings.Contains(n, "放弃") {
		t.Fatalf("owner notice: %q", n)
	}

	svc.set(func(f *fakeSvc) { f.ready, f.healthCode, f.resumes = true, http.StatusServiceUnavailable, 0 })
	res = r.dep.Restart(context.Background(), s)
	if res.Result != ResultFailed || !strings.Contains(r.notices(), "健康检查未通过") {
		t.Fatalf("unhealthy restart: %+v notices %q", res, r.notices())
	}
	if _, resumes, draining := svc.counts(); resumes != 1 || draining {
		t.Fatalf("after unhealthy restart: resumes %d draining %v", resumes, draining)
	}
}
