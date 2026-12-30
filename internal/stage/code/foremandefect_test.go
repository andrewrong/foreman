package code

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// D-138 2: a coder result with foreman_defect is the foreman_defect event, with
// the session's text redacted and the reason as the Run's note; it is neither
// run_ok nor a bad_result.
func TestCoderForemanDefectBecomesAnEvent(t *testing.T) {
	t.Parallel()
	res := ctxmd.Result{Parsed: &api.Result{Status: "spec_conflict", Note: "other note",
		ForemanDefect: &model.ForemanDefect{Reason: "CI reads\na PR body line", Evidence: "log: missing line", Workaround: "commit trailer"}}}
	ev := EventOf(res)
	if ev.Name != model.EventForemanDefect {
		t.Fatalf("event %s (%s), want %s", ev.Name, ev.Detail, model.EventForemanDefect)
	}
	if ev.Defect == nil || ev.Defect.Reason != "CI reads a PR body line" || ev.Defect.Workaround != "commit trailer" {
		t.Errorf("defect %+v", ev.Defect)
	}
	if !strings.HasPrefix(ev.Note, "foreman_defect: ") {
		t.Errorf("note %q", ev.Note)
	}
}

// D-223 2: a coder result with status env_blocked is the coder_env_blocked
// event carrying the coder's note; it is not a bad_result.
func TestCoderEnvBlockedBecomesAnEvent(t *testing.T) {
	t.Parallel()
	ev := EventOf(ctxmd.Result{Parsed: &api.Result{Status: "env_blocked", Note: "go test: operation not permitted"}})
	if ev.Name != model.EventCoderEnvBlocked || ev.Detail != "go test: operation not permitted" {
		t.Fatalf("event %s (%s)", ev.Name, ev.Detail)
	}
}
