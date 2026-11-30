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

func TestFinishCarriesTheAsk(t *testing.T) {
	t.Parallel()
	req := model.RescueInput{RunID: "r1", Scope: "requirement"}
	head := `{"schema_version":1,"run_id":"r1","role":"rescuer","status":"ok","decision":"ask_owner"`
	ask := `,"ask":{"category":"E","title":"t","situation":"s","options":[{"id":"replan","label":"l","effect":"e"},{"id":"drop","label":"d","effect":"e"}],"recommended":"drop"}}`
	ev := Finish([]byte(head+ask), model.Event{}, req)
	if ev.Name != model.EventRescueDecision || ev.Ask == nil || ev.Ask.Category != "E" || ev.Ask.Recommended != "drop" || len(ev.Ask.Options) != 2 {
		t.Errorf("event %+v ask %+v", ev, ev.Ask)
	}
	if bad := Finish([]byte(head+"}"), model.Event{}, req); bad.Name != model.EventBadResult || bad.Ask != nil {
		t.Errorf("ask_owner without ask: %+v", bad)
	}
}

// D-138 2: the decision foreman_defect carries the defect to the state machine.
func TestFinishCarriesTheForemanDefect(t *testing.T) {
	t.Parallel()
	req := model.RescueInput{RunID: "r1", Scope: "requirement"}
	head := `{"schema_version":1,"run_id":"r1","role":"rescuer","status":"ok","decision":"foreman_defect"`
	ev := Finish([]byte(head+`,"foreman_defect":{"reason":"r","evidence":"e"}}`), model.Event{}, req)
	if ev.Name != model.EventRescueDecision || ev.Decision != "foreman_defect" || ev.Defect == nil || ev.Defect.Evidence != "e" {
		t.Errorf("event %+v defect %+v", ev, ev.Defect)
	}
	if bad := Finish([]byte(head+`}`), model.Event{}, req); bad.Name != model.EventBadResult {
		t.Errorf("a foreman_defect decision without the object is %s, want bad_result", bad.Name)
	}
}
