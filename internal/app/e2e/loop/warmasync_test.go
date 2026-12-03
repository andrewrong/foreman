package loop

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// warmGate is a ToolchainSource the real warm-up asks for the checkout's
// toolchain; it holds the warm-up until the test lets it go.
type warmGate struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *warmGate) Toolchain(ctx context.Context, _ string) (launch.Toolchain, error) {
	g.once.Do(func() { close(g.entered) })
	select {
	case <-g.release:
		return launch.Toolchain{}, nil
	case <-ctx.Done():
		return launch.Toolchain{}, ctx.Err()
	}
}

// With the startup warm-up blocked (the default branch moved, so the cache is
// stale), the daemon is already healthy (keeper's 60 s settle, D-241), its
// startup lines say the cache is warming, and the scheduler dispatches nothing
// that needs the cache; once the warm-up ends the requirement runs to done.
func TestHealthOkBeforeCacheWarm(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	_ = gh
	cfg := f.Config(clk, ghURL, func(string, state.Event, state.Outcome) {})
	f.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves") // the seeded cache is now stale
	gate := &warmGate{entered: make(chan struct{}), release: make(chan struct{})}
	cfg.Toolchain, cfg.WarmAsync = gate, true
	a, err := app.Compose(context.Background(), cfg) // must return while the warm-up is blocked
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	SeedReq(t, a, clk, ReqID)
	<-gate.entered

	srv := httptest.NewServer(server.Source{Lifecycle: a.LifecycleHooks(clk), Startup: a.StartupLines}.ServiceHandler())
	t.Cleanup(srv.Close)
	health := func() (int, server.HealthInfo) {
		t.Helper()
		resp, err := http.Get(srv.URL + server.HealthPath)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var h server.HealthInfo
		if err := json.NewDecoder(resp.Body).Decode(&h); err != nil {
			t.Fatal(err)
		}
		return resp.StatusCode, h
	}
	warmLine := func() string {
		for _, l := range a.StartupLines() {
			if strings.HasPrefix(l, "cache-warm") {
				return l
			}
		}
		return ""
	}

	sv := serve(t, a, cfg, clk, app.DefaultTick, a.Sched.WaitSessions)
	<-sv.ticks
	for i := 0; i < 3; i++ {
		if sv.step(app.DefaultTick) {
			t.Fatal("the scheduler progressed while the cache was warming")
		}
		if code, h := health(); code != http.StatusOK || !h.OK {
			t.Fatalf("health = %d %+v while warming, want 200 ok", code, h)
		}
	}
	if l := warmLine(); !strings.Contains(l, "warming") || !strings.Contains(l, ": ok:") {
		t.Errorf("cache-warm line while warming = %q", l)
	}
	var runs int
	Query(t, a, `SELECT COUNT(*) FROM runs`, &runs)
	if runs != 0 {
		t.Fatalf("%d runs started before the cache was warm", runs)
	}

	close(gate.release)
	a.WaitWarm()
	if l := warmLine(); !strings.Contains(l, "warmed at") {
		t.Errorf("cache-warm line after the warm-up = %q", l)
	}
	open := func() int {
		var n int
		Query(t, a, `SELECT COUNT(*) FROM steps WHERE state <> 'done'`, &n)
		return n
	}
	for i := 0; i < 200 && open() > 0; i++ {
		sv.step(app.DefaultTick)
	}
	if open() > 0 {
		t.Fatalf("requirement not done after the warm-up\n%s", sv.out.String())
	}
	if code, h := health(); code != http.StatusOK || !h.OK {
		t.Errorf("health = %d %+v after the warm-up", code, h)
	}
}
