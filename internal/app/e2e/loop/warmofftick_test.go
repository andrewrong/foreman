package loop

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// blockedWarm is a toolchain resolver that holds every warm-up of the loop's
// config until its context ends.
type blockedWarm struct {
	calls   atomic.Int32
	entered chan string // the git settings of the checkout being warmed
	ended   chan error  // why the context of a warm-up ended
}

func (b *blockedWarm) Toolchain(ctx context.Context, src string) (launch.Toolchain, error) {
	b.calls.Add(1)
	conf, err := os.ReadFile(filepath.Join(src, ".git", "config"))
	if err != nil {
		return launch.Toolchain{}, err
	}
	b.entered <- string(conf)
	<-ctx.Done()
	b.ended <- context.Cause(ctx)
	return launch.Toolchain{}, ctx.Err()
}

type warmLoop struct {
	s      *Scenario
	b      *blockedWarm
	out    *SyncBuf
	ticks  chan bool
	cancel context.CancelFunc
	done   chan error
}

// serveBlockedWarm runs the real loop over s with a warm-up that never ends by
// itself; unlike kit.Serve it does not wait for the warm-up after a tick.
func serveBlockedWarm(t *testing.T, s *Scenario) *warmLoop {
	t.Helper()
	w := &warmLoop{s: s, b: &blockedWarm{entered: make(chan string, 10), ended: make(chan error, 10)},
		out: &SyncBuf{}, ticks: make(chan bool, 1000), done: make(chan error, 1)}
	cfg := s.Cfg
	cfg.Toolchain = w.b
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	t.Cleanup(cancel)
	go func() {
		w.done <- s.App.Serve(ctx, cfg, app.LoopOptions{Tick: app.DefaultTick, Out: w.out, OnTick: func(p bool, err error) {
			if err != nil {
				t.Errorf("tick error: %v", err)
			}
			s.App.Sched.WaitSessions()
			s.App.WaitBackground()
			w.ticks <- p
		}})
	}()
	<-w.ticks
	return w
}

func (w *warmLoop) step(d time.Duration) {
	w.s.Clk.Advance(d)
	<-w.ticks
}

func (w *warmLoop) stop(t *testing.T) {
	t.Helper()
	w.cancel()
	if err := <-w.done; err != nil {
		t.Fatalf("Serve = %v", err)
	}
}

// D-687: a warm-up runs beside the loop. While it blocks, the loop ticks,
// dispatches the requirement to done and answers /health; only one warm-up runs;
// it works in its own checkout, not in the integration directory; shutdown
// cancels it and waits for it.
func TestServeTicksAndDispatchesWhileWarmBlocks(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.F.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves")
	w := serveBlockedWarm(t, s)
	srv := httptest.NewServer(server.Source{Lifecycle: s.App.LifecycleHooks(s.Clk), Startup: s.App.StartupLines}.ServiceHandler())
	t.Cleanup(srv.Close)
	for i := 0; i < 200 && !s.AllDone(); i++ {
		w.step(app.DefaultTick)
		resp, err := http.Get(srv.URL + server.HealthPath)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("health = %d while the warm-up blocks, want 200", resp.StatusCode)
		}
	}
	if !s.AllDone() {
		t.Fatalf("requirement not done while the warm-up blocks; rows %v\n%s", s.Rows, w.out.String())
	}
	conf := <-w.b.entered
	if !strings.Contains(conf, "warm-integrate") {
		t.Errorf("the warm-up's checkout is not taken from its own directory:\n%s", conf)
	}
	if n := w.b.calls.Load(); n != 1 {
		t.Errorf("%d warm-ups started while one was running, want 1", n)
	}
	if len(w.b.ended) != 0 {
		t.Fatalf("the warm-up ended early: %v", <-w.b.ended)
	}
	w.stop(t)
	if len(w.b.ended) != 1 {
		t.Fatal("Serve returned without cancelling and awaiting the warm-up")
	}
}

// D-687: a warm-up past its time limit is cancelled, logged and counted as a
// failed warm-up, and tried again later.
func TestServeWarmTimeLimitIsLoggedAndRetried(t *testing.T) {
	t.Parallel()
	s := NewScenarioSeeded(t, NoSeed)
	s.F.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves")
	if err := s.App.Mirror.Update(context.Background()); err != nil {
		t.Fatal(err)
	}
	w := serveBlockedWarm(t, s)
	<-w.b.entered
	w.step(30 * time.Minute)
	if cause := <-w.b.ended; !errors.Is(cause, context.DeadlineExceeded) {
		t.Fatalf("warm-up ended with %v, want its time limit", cause)
	}
	s.App.WaitWarm()
	if log := w.out.String(); !strings.Contains(log, "time limit") {
		t.Errorf("the expiry is not logged:\n%s", log)
	}
	for range 3 {
		w.step(app.DefaultTick)
		s.App.WaitWarm()
	}
	if n := w.b.calls.Load(); n != 1 {
		t.Fatalf("%d warm-ups right after an expiry, want no immediate retry", n)
	}
	w.step(time.Hour)
	<-w.b.entered
	w.stop(t)
}
