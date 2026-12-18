package deploy

import (
	"context"
	"strings"
	"testing"
)

// test:deploy-request-during-drain-queued (D-312): a deploy request that
// arrives while the same service's previous deploy waits for its drain is not
// dropped. The newest target wins; once the drain is over the first switch is
// finished and the newer version is deployed, recorded and notified.
func TestDeployRequestDuringDrainQueued(t *testing.T) {
	t.Parallel()
	r, self, svc, _ := drainRig(t)
	k, owner := newKeeper(r, self)
	ctx := context.Background()
	poll := func() {
		t.Helper()
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(sha string) {
		t.Helper()
		if err := Enqueue(r.home, Request{Service: self.Name, Manual: true, SHA: sha}); err != nil {
			t.Fatal(err)
		}
	}

	v2 := commitForeman(r, "ok")
	ask(v2)
	poll() // the service is busy: v2 waits for its drain
	if r.dep.parked[self.Name] == nil {
		t.Fatal("the first deploy is not draining")
	}

	// Two more requests arrive while it drains; the newest target wins.
	commitForeman(r, "ok")
	v4 := commitForeman(r, "ok")
	ask("")
	poll()
	ask(v4)
	poll()
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "排队") {
		t.Fatalf("the owner was not told the request is queued: %q", n)
	}

	svc.set(func(f *fakeSvc) { f.ready = true })
	r.clk.Advance(BusyEvery)
	poll() // v2 switches; the queued request runs right after it
	for i := 0; i < 3 && r.dep.parked[self.Name] != nil; i++ {
		r.clk.Advance(BusyEvery)
		poll()
	}
	if got := CurrentSHA(self); got != v4 {
		t.Fatalf("current %q, want the newest request %q", got, v4)
	}
	var to []string
	for _, rec := range Records(self) {
		if rec.Result == ResultOK {
			to = append(to, rec.To)
		}
	}
	if len(to) < 2 || to[len(to)-2] != v2 || to[len(to)-1] != v4 {
		t.Fatalf("ok records go to %v, want ... %s then %s", to, v2, v4)
	}
}
