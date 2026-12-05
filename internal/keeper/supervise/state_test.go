package supervise

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"
)

// test:keeper-publishes-service-availability (D-326): the keeper writes the
// real state of a service to run/state.json after each reconcile, so
// `foreman status` (another process) does not call a sick service running.
func TestKeeperPublishesServiceAvailability(t *testing.T) {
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
	if _, ok := ReadState(sp.Dir); ok {
		t.Fatal("healthy service published as unavailable")
	}
	sick.Store(true)
	since := clk.Now()
	s.Reconcile(ctx, []Spec{sp})
	clk.Advance(10 * time.Minute)
	s.Reconcile(ctx, []Spec{sp})
	st, ok := ReadState(sp.Dir)
	if !ok || st.Reason != ReasonHealth || !st.Since.Equal(since) {
		t.Fatalf("failing health: %+v %v, want health since %v", st, ok, since)
	}
	sick.Store(false)
	s.Reconcile(ctx, []Spec{sp})
	if _, ok := ReadState(sp.Dir); ok {
		t.Fatal("recovered service still published as unavailable")
	}
}

// A crash loop is unavailable from the moment the backoff holds the service
// back, and the outage keeps its start across restarts that die again.
func TestKeeperPublishesCrashLoop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := spec(t, "svc", "exit:1")
	s, clk, _ := newSup()
	for range FreeRestarts + 1 {
		s.Reconcile(ctx, []Spec{sp})
		<-s.procs["svc"].done
	}
	if _, ok := ReadState(sp.Dir); ok {
		t.Fatal("free restarts are not an outage")
	}
	noted := clk.Now()
	s.Reconcile(ctx, []Spec{sp}) // sixth exit: backoff starts
	st, ok := ReadState(sp.Dir)
	if !ok || st.Reason != ReasonStart || !st.Next.Equal(noted.Add(FirstDelay)) || st.Since.IsZero() {
		t.Fatalf("backoff: %+v %v", st, ok)
	}
	clk.Advance(FirstDelay)
	s.Reconcile(ctx, []Spec{sp}) // restarted, exits again at once
	<-s.procs["svc"].done
	clk.Advance(time.Second)
	s.Reconcile(ctx, []Spec{sp})
	if st2, ok := ReadState(sp.Dir); !ok || !st2.Since.Equal(st.Since) {
		t.Fatalf("since moved while the outage lasted: %+v vs %+v", st2, st)
	}
}

func TestKeeperPublishesStartFailure(t *testing.T) {
	t.Parallel()
	sp := spec(t, "svc", "block")
	sp.Run = []string{"/nonexistent/service-binary"}
	s, _, _ := newSup()
	s.Reconcile(context.Background(), []Spec{sp})
	if st, ok := ReadState(sp.Dir); !ok || st.Reason != ReasonStart {
		t.Fatalf("start failure: %+v %v", st, ok)
	}
}

func TestKeeperOwnerStopIsNotAnOutage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	sp := spec(t, "svc", "block")
	sp.Run = []string{"/nonexistent/service-binary"}
	s, _, _ := newSup()
	s.Reconcile(ctx, []Spec{sp})
	if err := os.MkdirAll(sp.runDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sp.StoppedMarker(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s.Reconcile(ctx, []Spec{sp})
	if _, ok := ReadState(sp.Dir); ok {
		t.Fatal("owner-stopped service published as unavailable")
	}
}
