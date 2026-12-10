package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
)

// basePollLimit bounds one project's look, a red commit's job log included.
const basePollLimit = 10 * time.Minute

// startBasePoll reads the default branch CI of the projects that are due, in the
// background so GitHub never stalls the loop (D-371); at most one runs at a
// time. ctx is the daemon's own: shutdown cancels the requests.
func (a *App) startBasePoll(ctx context.Context, cfg Config, out io.Writer) {
	if !a.baseBusy.CompareAndSwap(false, true) {
		return
	}
	a.healthWG.Add(1)
	go func() {
		defer a.healthWG.Done()
		defer a.baseBusy.Store(false)
		a.pollBases(ctx, cfg, out)
	}()
}

// pollBases covers the served projects; tracking-only ones have no scheduler to
// file a fix requirement and are not in a.Projects (D-371).
func (a *App) pollBases(ctx context.Context, cfg Config, out io.Writer) {
	watch := failure.BaseWatch{Global: a.Stores.Global, Work: a.Stores.Work, Clock: cfg.Clock, Send: a.ciSend, Quiet: a.ciQuiet}
	every := cfg.Pipeline.BasePoll()
	if a.basePolled == nil {
		a.basePolled = map[string]time.Time{}
	}
	for _, p := range a.Projects {
		now := cfg.Clock.Now()
		if last, ok := a.basePolled[p.ProjectID]; (ok && now.Sub(last) < every) || !a.Onboard.Served(p.ProjectID) {
			continue
		}
		a.basePolled[p.ProjectID] = now
		clock.Bounded(ctx, cfg.Clock, basePollLimit, func(c context.Context) {
			call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: p.ProjectID, Role: "foreman"}}
			st, err := a.Ops.PollBase(c, call, p.Repo, p.Integ.Default)
			if err == nil {
				err = watch.Observe(c, p.ProjectID, st)
			}
			// A gate wait sent nothing; the next interval asks again.
			if waiting := (ops.Waiting{}); err != nil && !errors.As(err, &waiting) && ctx.Err() == nil {
				a.say(out, fmt.Sprintf("base ci %s: %v", p.ProjectID, err), "project", p.ProjectID, "error", err.Error())
			}
		})
	}
}
