package retry

import (
	"context"
	"strings"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// coderUnknownStatus writes a result.json whose status foreman does not know.
func coderUnknownStatus() scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"coder",` +
			`"status":"needs_human","note":"the vendored fixture is read-only; ask the owner to unlock it"}`}},
		{Finish: &scripted.Finish{Turns: 1, Input: 10, Output: 2, Text: "stuck"}},
	}}
}

// A coder that ends with a status foreman does not know is a bad_result, but
// what it said is not lost: after two of them the step escalates, and the
// status value and the session's own text show in `foreman status` while the
// step waits for the rescue, then in the rescuer's notebook.
func TestBadResultDetailReachesRescueAndStatus(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("rescuer", rescuerWrites(`"status":"ok","decision":"ask_owner"`))
	s.Q.Push("coder", coderUnknownStatus())
	s.Until(40, "escalation", func() bool { _, _, reason := s.StepPos(Step1); return reason == "rescue" })

	st, err := server.Collect(context.Background(), s.App.Stores.Work, s.Clk.Now().Add(time.Second), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	text := client.Render(st, time.UTC)
	for _, want := range []string{"needs_human", "vendored fixture is read-only"} {
		if !strings.Contains(text, want) {
			t.Errorf("status lacks %q:\n%s", want, text)
		}
	}

	s.Until(10, "rescue decided", func() bool { _, _, reason := s.StepPos(Step1); return reason == "hold" })
	rescuers := s.RunsOf("rescuer")
	if len(rescuers) != 1 {
		t.Fatalf("rescuer runs %+v, want one", rescuers)
	}
	raw := s.RawContext(rescuers[0].ID)
	for _, want := range []string{"needs_human", "vendored fixture is read-only"} {
		if !strings.Contains(raw, want) {
			t.Errorf("rescuer notebook lacks %q:\n%s", want, raw)
		}
	}
}
