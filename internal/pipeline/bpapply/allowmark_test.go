package bpapply

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// markEvent is what the check stage says when nothing but new allow marks is
// left of its refusal.
func markEvent() blueprint.Event {
	return blueprint.Event{Name: model.EventMarkAsk, Detail: model.MarkAskPrefix + "cfg.txt 第 1 行", FailingTests: []string{"privguard"}, LogTail: "build fakes at run time"}
}

// recheck sends the coder's next result to the check.
func (e *bpEnv) recheck(id string) {
	e.t.Helper()
	m := e.machine(id)
	for _, ev := range []blueprint.Event{{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: m.SessionIDs[0]}, {Name: "coder_ok"}} {
		if _, err := e.bp.Apply(context.Background(), id, ev); err != nil {
			e.t.Fatalf("%s: %v", ev.Name, err)
		}
	}
}

func (e *bpEnv) step(id string, ev blueprint.Event) blueprint.Machine {
	e.t.Helper()
	if _, err := e.bp.Apply(context.Background(), id, ev); err != nil {
		e.t.Fatalf("%s: %v", ev.Name, err)
	}
	return e.machine(id)
}

// held brings id to the owner's question, after its one round for the marks.
func (e *bpEnv) held(id string) (askID string) {
	e.t.Helper()
	e.req(id, "")
	e.toCoding(id)
	e.step(id, blueprint.Event{Name: "coder_ok"})
	if m := e.step(id, markEvent()); m.State != blueprint.Queued || m.OpenAsk || m.RepairRounds != 0 {
		e.t.Fatalf("the first new mark is the coder's to fix: %+v", m)
	}
	var problem string
	e.scan(`SELECT log_tail FROM findings WHERE kind = 'check' AND status = 'open'`, &problem)
	if !strings.Contains(problem, "build fakes at run time") {
		e.t.Fatalf("the coder's finding: %q", problem)
	}
	e.recheck(id)
	if m := e.step(id, markEvent()); m.State != blueprint.HoldPrivacy || !m.OpenAsk {
		e.t.Fatalf("held: %+v", m)
	}
	e.scan(`SELECT id FROM asks WHERE req_id = '`+id+`' AND status = 'open'`, &askID)
	return askID
}

// test:blueprint-allow-mark-question-two-answers (D-709, B126, B125, B122,
// B123): a new mark costs the coder one round, whatever its repair rounds say;
// the next one holds the requirement with two answers.
func TestBlueprintAllowMarkQuestionTwoAnswers(t *testing.T) {
	t.Parallel()
	for answer, state := range map[string]string{OptionMarkOK: blueprint.Checking, OptionMarkReal: blueprint.Queued} {
		e := newBPEnv(t)
		id := e.held("R-p-3")
		var what, opts string
		e.scan(`SELECT what, options FROM asks WHERE req_id = 'R-p-3' AND status = 'open'`, &what, &opts)
		if what != "cfg.txt 第 1 行" || !strings.Contains(opts, "是假的，放行") || !strings.Contains(opts, "是真的，删掉") || strings.Contains(opts, `"drop"`) {
			t.Errorf("question %q options %s", what, opts)
		}
		if err := e.bp.OwnerAnswer(context.Background(), "R-p-3", id, answer); err != nil {
			t.Fatalf("%s: %v", answer, err)
		}
		if m := e.machine("R-p-3"); m.State != state || m.OpenAsk {
			t.Errorf("after %s: %+v", answer, m)
		}
	}
}

// test:blueprint-allow-mark-real-is-bounded (D-709, B123, B124): "real, delete
// it" with the coder leaving it counts as a repair round; past the limit the
// requirement is handed off.
func TestBlueprintAllowMarkRealIsBounded(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	e := newBPEnv(t)
	askID := e.held("R-p-4")
	for round := 1; ; round++ {
		if err := e.bp.OwnerAnswer(ctx, "R-p-4", askID, OptionMarkReal); err != nil {
			t.Fatal(err)
		}
		m := e.machine("R-p-4")
		if m.State == blueprint.HandedOff {
			if round != blueprint.RepairCap+1 {
				t.Fatalf("handed off at answer %d", round)
			}
			break
		}
		if m.State != blueprint.Queued || m.RepairRounds != round || round > blueprint.RepairCap {
			t.Fatalf("answer %d: %+v", round, m)
		}
		var problem string
		e.scan(`SELECT log_tail FROM findings WHERE kind = 'check' AND status = 'open'`, &problem)
		if !strings.Contains(problem, "is real") || !strings.Contains(problem, "cfg.txt 第 1 行") {
			t.Fatalf("the coder's finding: %q", problem)
		}
		e.recheck("R-p-4")
		if m := e.step("R-p-4", markEvent()); m.State != blueprint.HoldPrivacy {
			t.Fatalf("round %d: %+v", round, m)
		}
		e.scan(`SELECT id FROM asks WHERE req_id = 'R-p-4' AND status = 'open'`, &askID)
	}
}
