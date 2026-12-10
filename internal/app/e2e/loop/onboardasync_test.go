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
)

// With the project's onboarding check held on GitHub (D-364), Compose has
// returned, the daemon answers /health with 200, and the scheduler starts
// no session of the project (no run, the requirement stays waiting); once the check passes the
// project is served and the requirement runs to done.
func TestHealthOkBeforeOnboardingChecks(t *testing.T) {
	t.Parallel()
	f := NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	gh, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	_ = ghURL
	var once, relOnce sync.Once
	reading, release := make(chan struct{}), make(chan struct{})
	held := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "/contents/.github/workflows") {
			once.Do(func() { close(reading) })
			<-release // the onboarding check waits on GitHub
		}
		gh.ServeHTTP(w, r)
	}))
	unhold := func() { relOnce.Do(func() { close(release) }) }
	t.Cleanup(func() { unhold(); held.Close() })
	cfg := f.Config(clk, held.URL, func(string, state.Event, state.Outcome) {})
	cfg.OnboardAsync = true
	a, err := app.Compose(context.Background(), cfg) // must return while the check is held
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	SeedReq(t, a, clk, ReqID)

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

	// The loop without serve()'s WaitBackground: a held check must not hold a tick.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	ticks := make(chan bool, 1000)
	out := &SyncBuf{}
	t.Cleanup(cancel)
	go func() {
		done <- a.Serve(ctx, cfg, app.LoopOptions{Tick: app.DefaultTick, Out: out, OnTick: func(p bool, _ error) { ticks <- p }})
	}()
	step := func() bool { clk.Advance(app.DefaultTick); return <-ticks }
	<-ticks
	<-reading
	for i := 0; i < 3; i++ {
		step()
		if code, h := health(); code != http.StatusOK || !h.OK {
			t.Fatalf("health = %d %+v while the check is held, want 200 ok", code, h)
		}
	}
	if a.Onboard.Served("p") {
		t.Fatal("project served before its check finished")
	}
	var runs int
	var bp string
	Query(t, a, `SELECT COUNT(*) FROM runs`, &runs)
	Query(t, a, `SELECT json_extract(bp, '$.state') FROM requirements`, &bp)
	if runs != 0 || bp != "waiting" {
		t.Fatalf("%d runs, requirement state %q for a project whose check is not finished; want 0 runs and still waiting", runs, bp)
	}

	unhold()
	a.WaitBackground()
	if !a.Onboard.Served("p") {
		t.Fatalf("project not served after its check passed: %v", a.OnboardLines())
	}
	open := func() int {
		var n int
		Query(t, a, `SELECT COUNT(*) FROM steps WHERE state <> 'done'`, &n)
		return n
	}
	for i := 0; i < 200 && open() > 0; i++ {
		step()
	}
	if open() > 0 {
		t.Fatalf("requirement not done once the project was served\n%s", out.String())
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("Serve = %v", err)
	}
}
