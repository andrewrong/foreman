package supervise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/healthlog"
)

// test:keeper-records-outages-in-health-history (D-493): the outage the keeper
// publishes in state.json (D-326) is also an episode in the health history:
// bad with its reason when it begins, ok when the service is well again.
func TestKeeperRecordsOutagesInHealthHistory(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	var sick atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if sick.Load() {
			http.Error(w, "no", 500)
		}
	}))
	defer srv.Close()
	sp := spec(t, "svc", "block")
	sp.Health, sp.RestartUnhealthy = srv.URL, time.Hour
	s, clk, _ := newSup()
	t.Cleanup(func() { s.Stop("svc", 0) })
	if err := s.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	s.Reconcile(ctx, []Spec{sp})
	sick.Store(true)
	s.Reconcile(ctx, []Spec{sp})
	bad := clk.Now()
	clk.Advance(10 * time.Minute)
	s.Reconcile(ctx, []Spec{sp})
	sick.Store(false)
	s.Reconcile(ctx, []Spec{sp})
	got := healthlog.Read(sp.Dir)
	if len(got) != 2 || got[0].Source != ReasonHealth || got[0].State != healthlog.Bad || got[0].At.After(bad) ||
		got[1].Source != ReasonHealth || got[1].State != healthlog.OK || got[1].At.Before(bad.Add(10*time.Minute)) {
		t.Fatalf("history = %+v, want health bad then ok", got)
	}
}
