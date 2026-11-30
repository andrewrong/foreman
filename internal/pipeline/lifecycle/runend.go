package lifecycle

import "github.com/andrewrong/foreman/internal/spec/model"

// OutcomeOf maps an event to E-RUN.outcome.
func OutcomeOf(name string) string {
	switch name {
	case model.EventCheckFail, model.EventL1Fail:
		return "check_failed"
	case model.EventReviewChanges:
		return "review_changes"
	case model.EventSpecConflict, model.EventForemanDefect: // no run outcome of its own: the note says foreman_defect
		return "spec_conflict"
	case model.EventInfra, model.EventDeadlinePassed, model.EventSessionSilent, model.EventNeedsAction, model.EventTickError:
		return "infra"
	case model.EventBadResult:
		return "bad_result"
	}
	return "ok"
}

// RunNote is E-RUN.note: the session's own note, and for a bad_result the
// detail, so that what the session said about an unusable result shows in
// status, the issue log and the rescuer notebook.
func RunNote(ev model.Event) string {
	if ev.Name == model.EventSessionSilent {
		return ev.Detail // the next Run of the step is told (Brief.Hint)
	}
	if ev.Name == model.EventBadResult && ev.Detail != "" {
		if ev.Note == "" {
			return ev.Detail
		}
		return ev.Detail + " | note: " + ev.Note
	}
	return ev.Note
}
