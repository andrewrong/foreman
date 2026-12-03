package app

import (
	"context"
	"sync"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// bgWarm is the startup cache warm-up running beside the daemon (D-241). It
// is only used when Config.WarmAsync is set; otherwise Compose warms inline.
type bgWarm struct {
	mu      sync.Mutex
	started bool
	running bool
	res     recover.Check
	cancel  context.CancelFunc
	done    chan struct{}
}

// startWarm warms every project cache in the background. Compose returns at
// once, so the listeners come up and /health answers while the warm-up runs;
// the scheduler skips its rounds until it is over (the caches are only read
// whole, never half-warmed). The outcome is logged and shown by StartupLines.
func (a *App) startWarm(ctx context.Context, cfg Config) {
	wctx, cancel := context.WithCancel(ctx)
	w := &a.bgWarm
	w.mu.Lock()
	w.started, w.running, w.cancel, w.done = true, true, cancel, make(chan struct{})
	done := w.done
	w.mu.Unlock()
	go func() {
		defer close(done)
		c := a.WarmCache(wctx, cfg)
		w.mu.Lock()
		w.res, w.running = c, false
		w.mu.Unlock()
		if a.log != nil {
			if c.OK {
				a.log.Info(c.String(), "check", c.Name, "ok", c.OK)
			} else {
				a.log.Warn(c.String(), "check", c.Name, "ok", c.OK)
			}
		}
	}()
}

// warming reports whether the startup warm-up is still running.
func (a *App) warming() bool {
	a.bgWarm.mu.Lock()
	defer a.bgWarm.mu.Unlock()
	return a.bgWarm.running
}

// WaitWarm blocks until the background startup warm-up is over (at once when
// there is none).
func (a *App) WaitWarm() {
	a.bgWarm.mu.Lock()
	done := a.bgWarm.done
	a.bgWarm.mu.Unlock()
	if done != nil {
		<-done
	}
}

// stopWarm cancels the background warm-up and waits for it.
func (a *App) stopWarm() {
	a.bgWarm.mu.Lock()
	cancel := a.bgWarm.cancel
	a.bgWarm.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.WaitWarm()
}

// StartupLines are the startup checks as text, with the cache-warm line of a
// background warm-up showing its state as of now: warming, or its result.
func (a *App) StartupLines() []string {
	lines := make([]string, 0, len(a.Startup)+1)
	for _, c := range a.Startup {
		lines = append(lines, c.String())
	}
	w := &a.bgWarm
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case !w.started:
	case w.running:
		lines = append(lines, recover.Check{Name: warmCheck, OK: true, Detail: "warming in background; work that needs the cache waits"}.String())
	default:
		lines = append(lines, w.res.String())
	}
	return lines
}
