package app

import (
	"context"
	"io"
	"sync"
	"sync/atomic"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// bgWarm is the warm-ups running beside the daemon: the startup one (D-241,
// only when Config.WarmAsync is set; otherwise Compose warms inline) and the
// re-warm of the loop (D-687).
type bgWarm struct {
	mu      sync.Mutex
	started bool
	running bool
	res     recover.Check
	cancel  context.CancelFunc
	done    chan struct{}

	rewarming atomic.Bool // one re-warm of the loop at a time
	rewarm    sync.WaitGroup
	owner     *warmOwner
}

// warmOwner ends every warm-up when the daemon closes and waits for it, the
// rehearsal's too (D-687). A nil owner (tests) does neither.
type warmOwner struct {
	life   context.Context
	end    context.CancelFunc
	mu     sync.Mutex
	closed bool
	active sync.WaitGroup
}

func (o *warmOwner) enter() bool {
	if o == nil {
		return true
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.closed {
		o.active.Add(1)
	}
	return !o.closed
}

func (o *warmOwner) leave() {
	if o != nil {
		o.active.Done()
	}
}

func (o *warmOwner) close() {
	if o == nil {
		return
	}
	o.mu.Lock()
	o.closed = true
	o.mu.Unlock()
	o.end()
	o.active.Wait()
}

// ownWarms ties every project's warm-ups to the daemon.
func (a *App) ownWarms() {
	o := &warmOwner{}
	o.life, o.end = context.WithCancel(context.Background())
	a.bgWarm.owner = o
	for _, p := range a.Projects {
		p.owner = o
	}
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

// startRewarm runs the re-warm of a scheduler round beside the loop, which it
// never holds up (D-687): Rewarm after a round that progressed, rewarmIdle
// otherwise. While one runs the next is not started; a later round looks again.
// ctx is the loop's: shutdown cancels the warm-up.
func (a *App) startRewarm(ctx context.Context, cfg Config, out io.Writer, progressed bool) {
	w := &a.bgWarm
	if !w.rewarming.CompareAndSwap(false, true) {
		return
	}
	w.rewarm.Add(1)
	go func() {
		defer w.rewarm.Done()
		defer w.rewarming.Store(false)
		look := a.rewarmIdle
		if progressed {
			look = a.Rewarm
		}
		if c, ran := look(ctx, cfg); ran && ctx.Err() == nil {
			a.say(out, c.String(), "check", c.Name, "ok", c.OK)
		}
	}()
}

// warming reports whether the startup warm-up is still running.
func (a *App) warming() bool {
	a.bgWarm.mu.Lock()
	defer a.bgWarm.mu.Unlock()
	return a.bgWarm.running
}

// WaitWarm blocks until the background warm-ups, of the startup and of the
// loop, are over (at once when there is none).
func (a *App) WaitWarm() {
	a.bgWarm.mu.Lock()
	done := a.bgWarm.done
	a.bgWarm.mu.Unlock()
	if done != nil {
		<-done
	}
	a.WaitRewarm()
}

// WaitRewarm blocks until the loop's re-warm is over; unlike WaitWarm it does
// not wait for the startup warm-up, which holds the rounds but not the loop.
func (a *App) WaitRewarm() { a.bgWarm.rewarm.Wait() }

// stopWarm cancels every warm-up and waits for it.
func (a *App) stopWarm() {
	a.bgWarm.mu.Lock()
	cancel := a.bgWarm.cancel
	a.bgWarm.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	a.bgWarm.owner.close()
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
