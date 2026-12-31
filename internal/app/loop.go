package app

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/app/logging"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/ops/privreview"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

// HeartbeatEvery is the heartbeat period (D-047 ③: every minute).
const HeartbeatEvery = time.Minute

// WaitBackground returns once the health checks and onboarding rechecks that
// ticks have started are finished. A test that moves a fake clock waits for it
// first: a recheck still reading GitHub when the clock jumps finds the reading
// stale and takes the project out of service for the next ticks.
func (a *App) WaitBackground() { a.healthWG.Wait() }

// HeartbeatFile is where foremand writes its heartbeat. It is a file, not a
// table: the database directory is locked by the running daemon, so a
// `foreman status` process could not open the store to read it.
func HeartbeatFile(home string) string { return filepath.Join(home, "heartbeat") }

// LoopOptions configures Serve.
type LoopOptions struct {
	// Tick is the pause between scheduler rounds. It must be positive.
	Tick time.Duration
	// Heartbeat is the heartbeat period; zero means HeartbeatEvery.
	Heartbeat time.Duration
	// Out receives one line per tick in which something happened.
	Out io.Writer
	// OnTick, if set, is called after every tick (also idle ones) once the
	// next tick is scheduled; tests use it to step the loop.
	OnTick func(progressed bool, err error)
	// OnBeat, if set, is called after every heartbeat write.
	OnBeat func()
}

// Serve is the resident loop of foremand (D-011): it ticks the scheduler
// every o.Tick and writes the heartbeat every o.Heartbeat, both on the
// injected clock, until ctx is done. Shutdown is orderly: no further tick
// is started, sessions are left running and detached (the next daemon takes
// them over, RT-5), nothing is killed.
//
// A tick that has begun is not interrupted: its context is detached from
// ctx, so a signal never cuts a git operation, a push or a Transition in
// half. Sessions are started detached (StartDetached takes no context), so
// they survive either way. A second signal kills the process at once.
//
// A failing tick does not stop the loop; its error is logged once for as
// long as it repeats unchanged.
func (a *App) Serve(ctx context.Context, cfg Config, o LoopOptions) error {
	if o.Tick <= 0 {
		return fmt.Errorf("serve: tick interval must be positive, got %s", o.Tick)
	}
	if o.Heartbeat <= 0 {
		o.Heartbeat = HeartbeatEvery
	}
	if o.Out == nil {
		o.Out = io.Discard
	}
	clk := cfg.Clock
	life := a.lifecycleOf(clk)
	life.Ticked() // the loop is fresh from its first moment, as the heartbeat is
	tick, beat := clk.NewTimer(0), clk.NewTimer(o.Heartbeat)
	defer tick.Stop()
	defer beat.Stop()
	a.beat(cfg, o.Out) // a fresh daemon is alive from its first moment
	var lastErr string
	a.jobs.Start(ctx, cfg.Jobs, cfg.Home, a.Stores.Global, a.Stores.Work, clk, func(l string) { a.say(o.Out, l) })
	var lastSweep time.Time // zero: the startup sweep of runs-failed/ (D-108)
	for {
		select {
		case <-ctx.Done():
			a.waitMirrors() // background fetches are cancelled by ctx
			a.waitTools()
			a.healthWG.Wait() // a health check in flight is cancelled by ctx and records nothing
			a.WaitRewarm()    // and so is a re-warm (D-687)
			a.jobs.Stop()     // a scheduled job is killed and noted (D-693)
			a.say(o.Out, "shutdown: signal received, sessions left running")
			return nil
		case <-beat.C():
			a.beat(cfg, o.Out)
			beat.Reset(o.Heartbeat)
			if o.OnBeat != nil {
				o.OnBeat()
			}
		case <-tick.C():
			a.volume.Tick(ctx)
			life.Ticked()
			lastSweep = a.sweepFailed(cfg, o.Out, lastSweep)
			// D-241: no scheduler round while the startup warm-up runs; the caches are not ready.
			var progressed bool
			var err error
			if !a.warming() {
				progressed, err = a.tickOnce(context.WithoutCancel(ctx), cfg, o.Out, &lastErr)
				a.startRewarm(ctx, cfg, o.Out, progressed)
			}
			bounded(ctx, clk, devHoldsLimit, a.recordDevHolds)
			bounded(ctx, clk, resourcesLimit, a.watchResources)
			bounded(ctx, clk, devHoldsLimit, a.tickRunRecords)
			bounded(ctx, clk, devHoldsLimit, func(c context.Context) { a.tickWindowNotes(c, cfg) })
			bounded(ctx, clk, checkoutLimit, func(c context.Context) { a.TickCheckouts(c, cfg) })
			bounded(ctx, clk, devHoldsLimit, func(c context.Context) { a.TickStalls(c, cfg) })
			bounded(ctx, clk, digestLimit, func(c context.Context) { a.tickDigest(c, cfg) })
			bounded(ctx, clk, cikitLimit, func(c context.Context) { a.tickCIKit(c, cfg) })
			a.tickMirrors(ctx, clk, cfg.Logf) // background; stops with ctx
			bounded(ctx, clk, backupLimit, func(c context.Context) { a.tickBackup(c, cfg, o.Out) })
			a.startCacheTrim(ctx, cfg, o.Out)
			a.startHealth(ctx, o.Out)
			a.startOnboardRecheck(ctx)
			a.startTools(ctx)
			a.startBasePoll(ctx, cfg, o.Out)
			a.StartGHMirror(ctx, cfg)
			a.startWorktreeSweep(ctx, cfg, o.Out)
			a.Privacy.Tick(ctx, cfg.PrivacyReview, cfg.Home, a.Stores.Global, clk, &a.healthWG, privreview.Owner{Limit: note.MaxText,
				Note: func(c context.Context, s string) error { return a.addMainNote(c, clk, s) },
				Log:  func(l string) { a.say(o.Out, l) }})
			a.sandbox.Tick(ctx, cfg.PrivacyReview.At, cfg.SrtPath, cfg.SrtSysvPath, cfg.NodeDir, a.Stores, clk, &a.healthWG) // D-719
			a.windows.Start(cfg.OwnerHome, clk.Now(), &a.healthWG, func(l string) { a.say(o.Out, l) })
			life.Ticked()
			tick.Reset(o.Tick)
			if o.OnTick != nil {
				o.OnTick(progressed, err)
			}
		}
	}
}

// Limits of the work the loop does after each scheduler round (D-202). The loop is one
// goroutine and /health reads its pulse: a step that waits on a network or a disk
// without end stops every requirement and reads as a dead daemon.
const (
	checkoutLimit  = 3 * time.Minute // one git fetch per project directory (D-565)
	devHoldsLimit  = 30 * time.Second
	resourcesLimit = 2 * time.Minute
	digestLimit    = 2 * time.Minute
	cikitLimit     = 2 * time.Minute
	backupLimit    = 10 * time.Minute
)

// bounded runs one step of the loop with a deadline on the injected clock; the step
// ends with the daemon's work, not with its shutdown signal, as before.
func bounded(ctx context.Context, clk clock.Clock, limit time.Duration, step func(context.Context)) {
	clock.Bounded(context.WithoutCancel(ctx), clk, limit, step)
}

// tickOnce runs one scheduler round.
func (a *App) tickOnce(ctx context.Context, cfg Config, out io.Writer, lastErr *string) (bool, error) {
	progressed, err := a.Sched.Tick(ctx)
	if err != nil {
		if msg := err.Error(); msg != *lastErr {
			a.sayError(out, fmt.Sprintf("%s tick: error: %s", cfg.Clock.Now().UTC().Format(time.RFC3339), msg), "error", msg)
			*lastErr = msg
		}
	} else {
		*lastErr = ""
	}
	if progressed {
		a.say(out, fmt.Sprintf("%s tick: progressed", cfg.Clock.Now().UTC().Format(time.RFC3339)))
	}
	return progressed, err
}

// beat writes the heartbeat (the clock's time, RFC 3339 UTC) atomically. A
// failed write is reported and the daemon goes on: a missing heartbeat is
// what tells the owner, and it is the owner's signal, not a reason to stop.
func (a *App) beat(cfg Config, out io.Writer) {
	path := HeartbeatFile(cfg.Home)
	tmp := path + ".tmp"
	body := cfg.Clock.Now().UTC().Format(time.RFC3339) + "\n"
	err := os.WriteFile(tmp, []byte(body), 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		a.sayError(out, fmt.Sprintf("heartbeat: %v", err), "error", err.Error())
	}
}

// ReadHeartbeat returns the time of the last heartbeat under home.
func ReadHeartbeat(home string) (time.Time, error) {
	raw, err := os.ReadFile(HeartbeatFile(home))
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
}

// say writes one daemon line: a record on the structured logger when one is
// configured (D-108), else a line on out. attrs are slog key/value pairs.
func (a *App) say(out io.Writer, msg string, attrs ...any) {
	logging.Say(a.log, out, slog.LevelInfo, msg, attrs...)
}

// sayError is say at the error level: a failing tick must not look like routine
// progress in the log (D-509).
func (a *App) sayError(out io.Writer, msg string, attrs ...any) {
	logging.Say(a.log, out, slog.LevelError, msg, attrs...)
}

// sweepFailed removes expired evidence of failed Runs at startup and once a
// day (D-108) and returns the time of the sweep that counts.
func (a *App) sweepFailed(cfg Config, out io.Writer, last time.Time) time.Time {
	now := cfg.Clock.Now()
	if !last.IsZero() && now.Sub(last) < failedSweepEvery {
		return last
	}
	n, err := recover.SweepFailedRuns(cfg.Home, now)
	switch {
	case err != nil:
		a.sayError(out, fmt.Sprintf("runs-failed sweep: %v", err), "error", err.Error())
	case n > 0:
		a.say(out, fmt.Sprintf("runs-failed sweep: removed %d expired entries", n), "removed", n)
	}
	return now
}

// failedSweepEvery is the period of the runs-failed/ sweep after startup.
const failedSweepEvery = 24 * time.Hour
