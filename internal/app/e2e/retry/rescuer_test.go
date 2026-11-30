package retry

import (
	"fmt"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/harness/scripted"
)

// rescuerWrites is a rescuer session that writes result.json with body (the
// JSON fields after role and status) and finishes.
// askOwnerFields is the body of a valid ask_owner result (D-134).
const askOwnerFields = `"status":"ok","decision":"ask_owner","note":"the test and the spec disagree","ask":{"category":"E","title":"Drop the sum requirement?",` +
	`"situation":"The test and the spec disagree about Sum and the coder cannot satisfy both.",` +
	`"options":[{"id":"replan","label":"Replan","effect":"The planner rewrites the steps; costs one more planner run."},` +
	`{"id":"drop","label":"Drop it","effect":"The requirement ends and its work is discarded."}],` +
	`"recommended":"replan","facts":[{"text":"sum_test.go fails","source":"sum_test.go:12"}],"inferred":["the spec is out of date"]}`

func rescuerWrites(fields string) scripted.Script {
	return scripted.Script{Actions: []scripted.Action{
		{Write: &scripted.Write{Path: "$RUN_DIR/result.json", Content: `{"schema_version":1,"run_id":"{{RUN_ID}}","role":"rescuer",` + fields + `}`}},
		{Finish: &scripted.Finish{Turns: 3, Input: 300, Output: 30, Text: "decided"}}}}
}

// exhaust makes the first step fail its check until it escalates: four coder
// attempts (the first failure sets guidance for nothing; the cap is 3 failures)
// and returns once the step waits for the rescue.
func exhaust(t *testing.T, s *Scenario) {
	t.Helper()
	for i := 1; i <= 4; i++ {
		s.Q.Push("coder", CoderCommits(fmt.Sprintf("attempt %d", i), map[string]string{"sum.go": SumGo, "sum_test.go": brokenTest(i),
			"attempt.txt": fmt.Sprintf("%d\n", i)}))
	}
	s.Until(60, "escalation", func() bool { _, _, reason := s.StepPos(Step1); return reason == "rescue" })
}

// test:rescuer-runs-and-decides (D-112): a step that exhausts its retries gets
// a rescuer Run that is dispatched, and its decision reaches the state machine.
// retry puts the step back in code with the guidance in the next coder's
// context and one more check round (S21); ask_owner puts the requirement's
// question to the owner (S24); a result that is not valid ends the rescue as
// rescue_failed (S26) and the owner hold is the technical one, H5, which D-110
// keeps off Telegram.
func TestRescuerRunsAndDecides(t *testing.T) {
	t.Parallel()
	t.Run("retry", rescuerRetries)
	t.Run("ask_owner", rescuerAsksOwner)
	t.Run("bad result", rescuerBadResult)
}

func rescuerRetries(t *testing.T) {
	{
		t.Parallel()
		s := NewScenario(t)
		s.Q.Push("rescuer", rescuerWrites(`"status":"ok","decision":"retry","guidance":"Make TestSumBroken pass: Sum must not be left unfinished."`))
		exhaust(t, s)
		if rs := s.RunsOf("rescuer"); len(rs) != 1 || rs[0].Status != "pending" || rs[0].Model != "opus" {
			t.Fatalf("rescuer runs %+v at escalation, want one pending opus Run", rs)
		}
		s.Q.Push("coder", CoderCommits("follow the guidance", OkFiles()))
		s.Finish()
		s.WantRows("S51+esc", "S21", "S04", "S40", "S05", "S41", "S06", "S42")

		rescuers := s.RunsOf("rescuer")
		if len(rescuers) != 1 || rescuers[0].Status != "ended" || rescuers[0].Outcome != "ok" {
			t.Fatalf("rescuer runs %+v, want one ended ok", rescuers)
		}
		coders := s.RunsOf("coder")
		if len(coders) != 5 {
			t.Fatalf("%d coder runs, want 4 attempts and the one after the rescue", len(coders))
		}
		if g := s.ContextOf(coders[4].ID)["Guidance from the rescuer"]; !strings.Contains(g, "Make TestSumBroken pass") {
			t.Errorf("coder context after the rescue lacks the guidance: %q", g)
		}
		if _, ok := s.ContextOf(coders[3].ID)["Guidance from the rescuer"]; ok {
			t.Error("a coder context before the rescue carries guidance")
		}
		var note string
		Query(t, s.App, `SELECT COALESCE(note, '') FROM runs WHERE id = '`+rescuers[0].ID+`'`, &note)
		if !strings.HasPrefix(note, "decision retry; guidance: Make TestSumBroken") {
			t.Errorf("rescuer run note %q", note)
		}

		nb := s.ContextOf(rescuers[0].ID)
		for _, title := range []string{"1. Goal and constraints", "2. Key decisions", "3. Roads ruled out", "4. Current state"} {
			if _, ok := nb[title]; !ok {
				t.Errorf("rescuer context lacks section %q: %v", title, nb)
			}
		}
		if !strings.Contains(nb["3. Roads ruled out"], "TestSumBroken") || !strings.Contains(nb["4. Current state"], "check_fail: 3 of 3") {
			t.Errorf("notebook lacks the check failure or the counter:\n%s\n%s", nb["3. Roads ruled out"], nb["4. Current state"])
		}
	}
}

func rescuerAsksOwner(t *testing.T) {
	{
		t.Parallel()
		s := NewScenario(t)
		s.Q.Push("rescuer", rescuerWrites(askOwnerFields))
		exhaust(t, s)
		s.Until(10, "decision applied", func() bool { _, _, reason := s.StepPos(Step1); return reason == "hold" })
		s.WantRows("S51+esc", "S24")
		if h := s.Hold(); h != "owner" {
			t.Errorf("hold %s after ask_owner, want owner", h)
		}
		if rs := s.RunsOf("rescuer"); len(rs) != 1 || rs[0].Status != "ended" || rs[0].Outcome != "ok" {
			t.Errorf("rescuer runs %+v, want one ended ok", rs)
		}
		var open int
		Query(t, s.App, `SELECT COUNT(*) FROM asks WHERE status = 'open'`, &open)
		if open != 1 {
			t.Errorf("%d open asks, want exactly the owner's question", open)
		}
		// The question the rescuer wrote is the one stored for the owner (D-134).
		var h, category, recommended, options, content string
		Query(t, s.App, `SELECT h_item, category, recommended, options, content FROM asks WHERE status = 'open'`,
			&h, &category, &recommended, &options, &content)
		if h != "H1" || category != "E" || recommended != "replan" || !strings.Contains(options, "costs one more planner run") ||
			!strings.Contains(content, "sum_test.go:12") {
			t.Errorf("stored ask: %s %s %s\n%s\n%s", h, category, recommended, options, content)
		}
	}
}

func rescuerBadResult(t *testing.T) {
	{
		t.Parallel()
		s := NewScenario(t)
		s.Q.Push("rescuer", rescuerWrites(`"status":"ok","decision":"retry"`)) // retry without guidance is invalid
		exhaust(t, s)
		s.Until(10, "rescue failed", func() bool { _, _, reason := s.StepPos(Step1); return reason == "hold" })
		s.WantRows("S51+esc", "S26")
		if rs := s.RunsOf("rescuer"); len(rs) != 1 || rs[0].Status != "ended" || rs[0].Outcome != "bad_result" {
			t.Errorf("rescuer runs %+v, want one ended bad_result", rs)
		}
		var h5 int
		Query(t, s.App, `SELECT COUNT(*) FROM asks WHERE status = 'open' AND h_item = 'H5'`, &h5)
		if h5 != 1 || s.Hold() != "owner" {
			t.Errorf("%d open H5 asks, hold %s; want the technical owner hold", h5, s.Hold())
		}
	}
}
