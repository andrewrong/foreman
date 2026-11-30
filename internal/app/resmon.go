package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/resource/history"
)

// watchResources runs the resource alert check (D-120 3). A failure is logged
// and never stops the loop: alerts are a view of the system.
func (a *App) watchResources(ctx context.Context) {
	if a.Watch == nil {
		return
	}
	if err := a.Watch.Tick(ctx); err != nil && a.log != nil {
		a.log.Warn("resource watch: " + err.Error())
	}
}

// attachAlerts sends the resource alerts through the owner notification path
// and holds the non-urgent ones back during its quiet window. A nil run (notify
// off) leaves the alerts in `foreman status` only.
func (a *App) attachAlerts(n *notifyRun) {
	if n == nil || a.Watch == nil {
		return
	}
	a.Watch.Send = n.tg.SendText
	a.Watch.Quiet = n.pump.Quiet.Active
}

// ResourceStatus is server.Source.Resources: the levels, last-hour GitHub
// calls and alert lines for `foreman status` (D-120 2).
func (a *App) ResourceStatus(ctx context.Context) *server.Resources {
	if a.Watch == nil {
		return nil
	}
	s, err := a.Watch.Snapshot(ctx)
	if err != nil && a.log != nil {
		a.log.Warn("resource status: " + err.Error())
	}
	conv := func(in []history.Line) []server.ResLine {
		out := make([]server.ResLine, len(in))
		for i, l := range in {
			out[i] = server.ResLine{Resource: l.Resource, Remaining: l.Remaining, Limit: l.Limit, ResetsAt: l.ResetsAt}
		}
		return out
	}
	return &server.Resources{GitHub: conv(s.GitHub), Models: conv(s.Models), RESTLastHour: s.RESTLastHour,
		GraphQLLastHour: s.GraphQLLastHour, Alerts: s.Alerts}
}
