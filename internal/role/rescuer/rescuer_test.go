package rescuer

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func TestFinishJudgesTheDecision(t *testing.T) {
	t.Parallel()
	step := model.RescueInput{RunID: "r1", Scope: "step"}
	req := model.RescueInput{RunID: "r1", Scope: "requirement"}
	head := `{"schema_version":1,"run_id":"r1","role":"rescuer",`
	cases := []struct {
		name, raw string
		in        model.RescueInput
		want      string // event name
		detail    string
	}{
		{"retry with guidance", head + `"status":"ok","decision":"retry","guidance":"fix  the\nmap"}`, step, model.EventRescueDecision, ""},
		{"retry without guidance", head + `"status":"ok","decision":"retry"}`, step, model.EventBadResult, "guidance required"},
		{"step decision at requirement scope", head + `"status":"ok","decision":"drop_step"}`, req, model.EventBadResult, "not in"},
		{"wrong run", strings.Replace(head, "r1", "r2", 1) + `"status":"ok","decision":"ask_owner"}`, step, model.EventBadResult, "run_id"},
		{"spec conflict is no decision", head + `"status":"spec_conflict"}`, step, model.EventBadResult, "status ok"},
	}
	for _, c := range cases {
		ev := Finish([]byte(c.raw), model.Event{}, c.in)
		if ev.Name != c.want || !strings.Contains(ev.Detail, c.detail) {
			t.Errorf("%s: event %s (%s), want %s containing %q", c.name, ev.Name, ev.Detail, c.want, c.detail)
		}
	}
	ev := Finish([]byte(cases[0].raw), model.Event{}, step)
	if ev.Decision != "retry" || ev.Guidance != "fix  the\nmap" || ev.Note != "decision retry; guidance: fix the map" {
		t.Errorf("event %+v", ev)
	}
	missing := Finish(nil, model.Event{Name: model.EventInfra, Detail: "timed out"}, step)
	if missing.Name != model.EventInfra {
		t.Errorf("a session without a file keeps its event, got %s", missing.Name)
	}
}
