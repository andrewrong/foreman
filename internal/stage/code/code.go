package code

import (
	"context"

	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// Run executes the code stage of a work step (running(code)) and returns the
// event for state.Transition: run_ok, spec_conflict, infra or bad_result.
func Run(ctx context.Context, env ctxmd.Env, r ctxmd.Request) (model.Event, error) {
	res, err := env.RunSession(ctx, r)
	if err != nil {
		return model.Event{}, err
	}
	return EventOf(res), nil
}

// EventOf maps a finished coder session to its event.
//
// An access_request result is reported as bad_result in M1 (grants are not
// applied to the sandbox yet); like any unknown status it keeps the status and
// the session's text in the detail.
func EventOf(res ctxmd.Result) model.Event {
	if res.Parsed == nil {
		return res.Event
	}
	if res.Parsed.ForemanDefect != nil {
		return ctxmd.ForemanDefectEvent(res)
	}
	ev := res.Event // carries the usage
	ev.Note = res.Parsed.Note
	switch res.Parsed.Status {
	case "ok":
		ev.Name = model.EventRunOK
		if n := len(res.Parsed.Commits); n > 0 {
			ev.Head = res.Parsed.Commits[n-1]
		}
	case "spec_conflict":
		ev.Name, ev.Detail = model.EventSpecConflict, res.Parsed.Note
	case "env_blocked":
		ev.Name, ev.Detail = model.EventCoderEnvBlocked, res.Parsed.Note
	case "objection":
		ev.Name, ev.Detail = model.EventCoderObjection, res.Parsed.Note
	case "access_request":
		return ctxmd.AccessRequestEvent(res)
	default:
		return ctxmd.UnsupportedEvent(res)
	}
	return ev
}
