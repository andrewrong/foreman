package app

import (
	"context"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/resource/history"
	"github.com/andrewrong/foreman/internal/resource/meter"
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
func (a *App) attachAlerts(n *notifywire.Channel) {
	if n == nil || a.Watch == nil {
		return
	}
	a.Watch.Send = n.SendText
	a.Watch.Quiet = n.Quiet
}

// ResourceStatus is server.Source.Resources: the levels, last-hour GitHub
// calls and alert lines for `foreman status` (D-120 2).
func (a *App) ResourceStatus(ctx context.Context) *server.Resources {
	if a.Watch == nil {
		return nil
	}
	if a.agyUsage != nil {
		a.agyUsage.Request(ctx) // D-521: a stale agy reading is refreshed for the next view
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
		GraphQLLastHour: s.GraphQLLastHour, Alerts: s.Alerts, Quota: a.quotaStatus()}
}

// quotaStatus is the model quota part of the status (D-515): the windows read
// so far and the pause line of the gate's model-resource floor.
func (a *App) quotaStatus() *server.Quota { return a.quotaStatusWith(a.meterCfg) }

// quotaStatusWith reports no quota at all when the gate config has no model
// kind: the pause line comes only from that config, never from a guess.
func (a *App) quotaStatusWith(mc meter.Config) *server.Quota {
	kind, ok := mc.Resolve("model/claude/" + quotaAccount + "/5h")
	if !ok {
		if a.log != nil {
			a.log.Warn("quota status: no model resource kind in the gate config")
		}
		return nil
	}
	q := &server.Quota{PausePct: 100 - kind.Floor.Of(100), Windows: []server.QuotaWindow{}}
	if a.Meters == nil {
		return q
	}
	now := a.Watch.Clock.Now()
	for _, w := range a.Meters.ModelWindows() {
		reset := !w.ResetsAt.IsZero() && now.After(w.ResetsAt) // D-527: rolled over, no newer reading
		stale := now.Sub(w.MeasuredAt) > meter.StaleAfter || reset
		q.Windows = append(q.Windows, server.QuotaWindow{Harness: w.Harness, Account: w.Account, Window: w.Window, UsedPct: w.UsedPct, ResetsAt: w.ResetsAt, MeasuredAt: w.MeasuredAt,
			Status: w.Status, Stale: stale, OverageStatus: w.OverageStatus, OverageReason: w.OverageReason, UsingOverage: w.UsingOverage, Source: w.Source, Reset: reset})
	}
	return q
}
