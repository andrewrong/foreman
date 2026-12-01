package stages

import (
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/stage/integrate"
)

// logTiming logs the two timeline facts only the integrate call knows (D-186):
// when GitHub opened the pull request this call created, and when the CI of
// the head was queued, started and ended (read with the L1 verdict, no extra
// API call).
func (i Integrate) logTiming(reqID string, res integrate.Result) {
	if i.Log == nil {
		return
	}
	if !res.Opened.IsZero() {
		i.Log.Info("pull request opened: "+reqID, "project", i.Project, "req", reqID, "event", "pr_opened",
			"pr", res.PR, "opened_at", res.Opened.UTC().Format(time.RFC3339))
	}
	if ev := res.Event; ev != nil && ev.CI != nil && (ev.Name == model.EventL1Pass || ev.Name == model.EventL1Fail) {
		i.Log.Info("ci timing: "+reqID, "project", i.Project, "req", reqID, "event", "ci_timing", "verdict", ev.Name, "head", ev.Head,
			"created_at", ev.CI.Created.UTC().Format(time.RFC3339), "started_at", ev.CI.Started.UTC().Format(time.RFC3339),
			"ended_at", ev.CI.Ended.UTC().Format(time.RFC3339))
	}
}
