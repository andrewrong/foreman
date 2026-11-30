// Package rescuer judges the output of a rescuer Run: result.json with a
// decision and, for retry, guidance (protocol-run.yaml PF-RESULT, D-112).
// Finish turns what a finished session left into the event value for the
// scheduler (MD-7: this package never calls state.Transition).
package rescuer

import (
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// File is the name of the file a rescuer session writes in its run directory.
const File = "result.json"

// Finish maps what a finished rescuer session left to an event: raw is the
// content of result.json (nil when there is none) and ev the event the session
// machinery made of its end (usage, and infra or bad_result when no file
// exists). The result is rescue_decision with the decision and guidance, or
// bad_result with the reasons; the scheduler sends rescue_failed for anything
// but rescue_decision. A rescue_decision also carries, in Note, the line the
// next notebook shows for this Run.
func Finish(raw []byte, ev model.Event, in model.RescueInput) model.Event {
	if raw == nil {
		return ev
	}
	res, err := api.ValidateResult(raw, api.ResultContext{RunID: in.RunID, Role: api.RoleRescuer, Scope: in.Scope})
	if err == nil && res.Status != "ok" {
		err = fmt.Errorf("result.json invalid: a rescuer must end with status ok and a decision, not %s", res.Status)
	}
	if err != nil {
		ev.Name, ev.Detail = model.EventBadResult, err.Error()
		return ev
	}
	ev.Name, ev.Decision, ev.Guidance, ev.Detail = model.EventRescueDecision, res.Decision, res.Guidance, res.Note
	ev.Ask = res.Ask
	if res.Decision == "foreman_defect" && res.ForemanDefect != nil {
		ev.Defect = &model.ForemanDefect{Reason: ctxmd.Bound(res.ForemanDefect.Reason), Evidence: ctxmd.Bound(res.ForemanDefect.Evidence),
			Workaround: ctxmd.Bound(res.ForemanDefect.Workaround)}
	}
	ev.Note = "decision " + res.Decision
	if res.Guidance != "" {
		ev.Note += "; guidance: " + strings.Join(strings.Fields(res.Guidance), " ")
	}
	return ev
}
