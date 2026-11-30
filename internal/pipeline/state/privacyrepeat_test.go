package state

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func refusalTail(commit, file string, line int) string {
	return "step refused by privguard: the changes hold something that must not be published; remove it (the matched text is not shown)\n" +
		file + "@" + commit + ":" + string(rune('0'+line)) + ": long-hex [P2]"
}

// D-160 3: a privguard refusal of a file and rule the requirement was already
// refused for does not go back to the coder or to the rescuer; it holds the
// requirement for the owner, whose ask reaches Telegram (H6), names file, line
// and rule, and leaves the retry counters alone.
func TestPrivacyRepeatAsksOwner(t *testing.T) {
	refuse := func(st, commit, file string, line int) Event {
		return Event{Name: "check_fail", FailingTests: []string{"privguard"}, LogTail: refusalTail(commit, file, line)}
	}
	t.Run("same file and rule", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-60")
		st := e.step("R-t-60", model.StepBuild, model.StateRunning, model.StageCheck)
		wantRow(t, e.transition(st, refuse(st, "aaaa1111", "fixtures/m.json", 4)).RowID, "S50")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st) // the retry, skipped
		out := e.transition(st, refuse(st, "bbbb2222", "fixtures/m.json", 6))
		wantRow(t, out.RowID, "S50d")
		wantInfo(t, e.info(st), "waiting", "check", "hold")
		if h := e.hold("R-t-60"); h != HoldOwner {
			t.Errorf("hold = %q, want owner", h)
		}
		if n := e.info(st).Counters["check_fail"]; n != 1 {
			t.Errorf("check_fail = %d, want 1 (only the first refusal counts)", n)
		}
		if n := e.count(`SELECT COUNT(*) FROM runs WHERE role = 'rescuer'`); n != 0 {
			t.Errorf("%d rescuer runs, want none", n)
		}
		var hitem, category, content, options string
		e.read(`SELECT h_item, COALESCE(category, ''), COALESCE(content, ''), options FROM asks WHERE req_id = 'R-t-60' AND status = 'open'`,
			nil, &hitem, &category, &content, &options)
		if hitem != "H6" || model.DevHold(hitem) || category != "F" {
			t.Errorf("ask item %q category %q: must be an owner item", hitem, category)
		}
		for _, want := range []string{"fixtures/m.json:6", "long-hex", "P2"} {
			if !strings.Contains(content, want) {
				t.Errorf("ask content lacks %q: %s", want, content)
			}
		}
		for _, want := range []string{`"resume"`, `"drop"`} {
			if !strings.Contains(options, want) {
				t.Errorf("options lack %s: %s", want, options)
			}
		}
	})
	t.Run("another file is not a repeat", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-61")
		st := e.step("R-t-61", model.StepBuild, model.StateRunning, model.StageCheck)
		wantRow(t, e.transition(st, refuse(st, "aaaa1111", "a.json", 4)).RowID, "S50")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
		wantRow(t, e.transition(st, refuse(st, "bbbb2222", "b.json", 4)).RowID, "S50")
		if h := e.hold("R-t-61"); h != HoldNone {
			t.Errorf("hold = %q, want none", h)
		}
	})
	t.Run("push refusal on the integrate step", func(t *testing.T) {
		e := newEnv(t)
		e.req("R-t-62")
		integ := e.step("R-t-62", model.StepIntegrate, model.StateWaiting, model.StageCheck,
			func(s *model.Step) { s.Reason = "ci" })
		fail := func(commit string) Event {
			return Event{Name: "l1_fail", FailingTests: []string{"privguard"}, LogTail: refusalTail(commit, "g.json", 2)}
		}
		wantRow(t, e.transition(integ, fail("aaaa1111")).RowID, "S31")
		e.exec(`UPDATE steps SET state = 'waiting', stage = 'check', reason = 'ci' WHERE id = ?`, integ)
		wantRow(t, e.transition(integ, fail("bbbb2222")).RowID, "S31d")
		if h := e.hold("R-t-62"); h != HoldOwner {
			t.Errorf("hold = %q, want owner", h)
		}
	})
}

// D-160: the owner's resume answer of a repeated privguard refusal sends the
// step back to the check, on the unchanged head, with no coder in between. A
// check that now passes moves on; one that still refuses goes to the coder
// (S50) instead of asking the owner again before anything ran.
func TestPrivacyResumeRechecksFirst(t *testing.T) {
	refuse := func(commit string) Event {
		return Event{Name: "check_fail", FailingTests: []string{"privguard"}, LogTail: refusalTail(commit, "fixtures/m.json", 4)}
	}
	held := func(t *testing.T, e *env, reqID string) string {
		t.Helper()
		e.req(reqID)
		st := e.step(reqID, model.StepBuild, model.StateRunning, model.StageCheck)
		wantRow(t, e.transition(st, refuse("aaaa1111")).RowID, "S50")
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st) // the coder retry, skipped
		wantRow(t, e.transition(st, refuse("bbbb2222")).RowID, "S50d")
		wantRow(t, e.transitionReq(reqID, Event{Name: "owner_answer", Answer: "resume", AnswerOption: "resume"}).RowID, "H14")
		if h := e.hold(reqID); h != HoldNone {
			t.Fatalf("hold = %q after resume, want none", h)
		}
		wantInfo(t, e.info(st), "queued", "check", "")
		if n := e.count(`SELECT COUNT(*) FROM runs WHERE role = 'coder'`); n != 0 {
			t.Fatalf("%d coder runs after resume, want none: the check comes first", n)
		}
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st) // the check run starts
		return st
	}
	t.Run("check passes now", func(t *testing.T) {
		e := newEnv(t)
		st := held(t, e, "R-t-70")
		wantRow(t, e.transition(st, Event{Name: "check_pass"}).RowID, "S41")
		wantInfo(t, e.info(st), "queued", "review", "")
	})
	t.Run("check still refuses", func(t *testing.T) {
		e := newEnv(t)
		st := held(t, e, "R-t-71")
		wantRow(t, e.transition(st, refuse("cccc3333")).RowID, "S50")
		wantInfo(t, e.info(st), "queued", "code", "")
		if h := e.hold("R-t-71"); h != HoldNone {
			t.Errorf("hold = %q, want none: the coder gets its attempt", h)
		}
		// the coder's attempt fails the same way: now it is asked about again
		e.exec(`UPDATE steps SET state = 'running', stage = 'check' WHERE id = ?`, st)
		wantRow(t, e.transition(st, refuse("dddd4444")).RowID, "S50d")
	})
}
