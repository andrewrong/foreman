package bpapply

import (
	"context"
	"errors"
	"slices"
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
		e.apply(id, ev)
	}
}

func (e *bpEnv) step(id string, ev blueprint.Event) blueprint.Machine {
	e.t.Helper()
	e.apply(id, ev)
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

// allowed is held plus the owner's "it is fake", then the machine as it is when
// the owner taps again: in state, with a live run and the edits of tune.
func (e *bpEnv) allowed(id, state string, tune func(*blueprint.Machine)) (askID string) {
	e.t.Helper()
	askID = e.held(id)
	if err := e.bp.OwnerAnswer(context.Background(), id, askID, OptionMarkOK); err != nil {
		e.t.Fatal(err)
	}
	m := e.machine(id)
	m.State = state
	if hold, ok := strings.CutPrefix(state, "hold_"); ok {
		m.Hold, m.OpenAsk, m.ResumeStage = hold, true, blueprint.Reviewing
		e.exec(`INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, sent_at, deadline, status) VALUES ('Q-later', ?, 'H4', 's', 'w', 'c', 'c', '[{"id":"raise"},{"id":"drop"}]', 'raise', '2026-01-01T00:00:00Z', '2026-01-02T00:00:00Z', 'open')`, id)
	}
	if state == blueprint.Coding {
		m.Active = m.SessionIDs[0]
	}
	if state == blueprint.Waiting {
		m.Reason, m.ResumeStage = "infra", blueprint.Merging
	}
	if tune != nil {
		tune(&m)
	}
	e.seed(id, m)
	e.exec(`INSERT INTO runs (id, req_id, role, status, scope, spec_version, dir, config_rev, input, pid, pid_start, started_at) VALUES ('live', ?, 'coder', 'running', 'requirement', 1, 'd', 0, '{}', 4242, 't0', '2020-01-01T00:00:00.000000000Z')`, id)
	return askID
}

func (e *bpEnv) one(q string) (v string) {
	e.t.Helper()
	e.scan(q, &v)
	return v
}

// test:blueprint-allow-mark-late-real (D-720, B127, B128, B129, B130, B131):
// "it is real" after the approval sends the requirement back from every state
// before the merge: the runs stop, later questions close, the coder gets the
// lines. The approval goes first; past the round limit it is a hand-off.
func TestBlueprintAllowMarkLateReal(t *testing.T) {
	t.Parallel()
	atCap := func(m *blueprint.Machine) { m.RepairRounds = blueprint.RepairCap }
	for name, c := range map[string]struct {
		from   string
		tune   func(*blueprint.Machine)
		to     string
		rounds int
	}{
		"queued":     {blueprint.Queued, nil, blueprint.Queued, 0},
		"coding":     {blueprint.Coding, atCap, blueprint.Queued, blueprint.RepairCap},
		"checking":   {blueprint.Checking, nil, blueprint.Queued, 1},
		"reviewing":  {blueprint.Reviewing, nil, blueprint.Queued, 1},
		"ci_wait":    {blueprint.CIWait, nil, blueprint.Queued, 1},
		"merging":    {blueprint.Merging, nil, blueprint.Queued, 1},
		"waiting":    {blueprint.Waiting, nil, blueprint.Queued, 1},
		"hold":       {blueprint.HoldCost, nil, blueprint.Queued, 1},
		"guardrail":  {blueprint.HoldGuardrail, nil, blueprint.Queued, 1},
		"at cap":     {blueprint.Merging, atCap, blueprint.HandedOff, blueprint.RepairCap},
		"handed off": {blueprint.HandedOff, nil, blueprint.HandedOff, 0},
	} {
		e := newBPEnv(t)
		id := "R-p-6"
		askID := e.allowed(id, c.from, c.tune)
		withdrawn := 0
		got, err := e.bp.RevokeMark(context.Background(), id, askID, func() error { withdrawn++; return nil })
		if err != nil || got.Refused != "" || got.Pushed || withdrawn != 1 {
			t.Errorf("%s: %+v withdrawn %d: %v", name, got, withdrawn, err)
			continue
		}
		m := e.machine(id)
		if m.State != c.to || got.State != c.to || m.RepairRounds != c.rounds {
			t.Errorf("%s: machine %+v, reported %s", name, m, got.State)
		}
		if st := e.one(`SELECT status FROM runs WHERE id = 'live'`); st != "killing" {
			t.Errorf("%s: run %s", name, st)
		}
		if ans := e.one(`SELECT status || '/' || answer FROM asks WHERE id = '` + askID + `'`); ans != "answered/"+OptionMarkReal {
			t.Errorf("%s: ask %s", name, ans)
		}
		if p := e.one(`SELECT group_concat(log_tail) FROM findings WHERE kind = 'check' AND status = 'open'`); !strings.Contains(p, "is real") || !strings.Contains(p, "cfg.txt 第 1 行") {
			t.Errorf("%s: the coder's finding %q", name, p)
		}
		open := e.column(`SELECT COALESCE(h_item, '') || recommended FROM asks WHERE req_id = ? AND status = 'open'`, id)
		if want := map[bool][]string{true: {"H5retry"}}[name == "at cap"]; !slices.Equal(open, want) {
			t.Errorf("%s: open asks %v, want %v", name, open, want)
		}
		if _, err := e.bp.RevokeMark(context.Background(), id, askID, func() error { withdrawn++; return nil }); err == nil || withdrawn != 1 {
			t.Errorf("%s: a second revoke ran: %v", name, err)
		}
	}
}

// test:blueprint-allow-mark-late-real-limits (D-720): nothing changes once the
// content is merged or a merge request is out; what a CI run published after
// the approval counts as pushed; a dropped requirement only loses the approval.
func TestBlueprintAllowMarkLateRealLimits(t *testing.T) {
	t.Parallel()
	const pr = `INSERT INTO pull_requests (req_id, number, head_branch, head_sha, state) VALUES ('R-p-7', 7, 'b', 'h', 'merged')`
	const ci = `INSERT INTO runs (id, req_id, role, status, scope, spec_version, dir, config_rev, input, started_at) VALUES ('ci', 'R-p-7', 'ci_watch', 'ended', 'requirement', 1, 'd', 0, '{}', '%')`
	for name, c := range map[string]struct {
		from, sql, refused, to string
		pushed                 bool
	}{
		"done":              {blueprint.Done, "", MarkMerged, blueprint.Done, false},
		"merged by hand":    {blueprint.HandedOff, pr, MarkMerged, blueprint.HandedOff, false},
		"merge request out": {blueprint.Merging, `UPDATE requirements SET bp = json_set(bp, '$.merge_sent', 1)`, MarkMerging, blueprint.Merging, false},
		"pushed since":      {blueprint.Merging, strings.Replace(ci, "%", "2099-01-01T00:00:00.000000000Z", 1), "", blueprint.Queued, true},
		"pushed before":     {blueprint.Checking, strings.Replace(ci, "%", "2020-01-01T00:00:00.000000000Z", 1), "", blueprint.Queued, false},
		"dropped":           {blueprint.Dropped, "", "", blueprint.Dropped, false},
	} {
		e := newBPEnv(t)
		askID := e.allowed("R-p-7", c.from, nil)
		if c.sql != "" {
			e.exec(c.sql)
		}
		withdrawn := false
		got, err := e.bp.RevokeMark(context.Background(), "R-p-7", askID, func() error { withdrawn = true; return nil })
		if err != nil || got.Refused != c.refused || got.Pushed != c.pushed || withdrawn != (c.refused == "") {
			t.Errorf("%s: %+v withdrawn %v: %v", name, got, withdrawn, err)
		}
		if m := e.machine("R-p-7"); m.State != c.to {
			t.Errorf("%s: state %s, want %s", name, m.State, c.to)
		}
		want := map[bool]string{true: OptionMarkReal, false: OptionMarkOK}[c.refused == ""]
		if ans := e.one(`SELECT answer FROM asks WHERE id = '` + askID + `'`); ans != want {
			t.Errorf("%s: answer %s, want %s", name, ans, want)
		}
	}
	e := newBPEnv(t)
	askID := e.allowed("R-p-7", blueprint.Checking, nil)
	fault := errors.New("no store")
	if _, err := e.bp.RevokeMark(context.Background(), "R-p-7", askID, func() error { return fault }); !errors.Is(err, fault) || e.machine("R-p-7").State != blueprint.Checking {
		t.Errorf("the requirement moved without the approval gone: %v", err)
	}
}

// test:blueprint-allow-mark-asked-again (D-720, B132): a question that may not
// show everything is closed and the check, which asks the full one, runs again.
func TestBlueprintAllowMarkAskedAgain(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	askID := e.held("R-p-8")
	if err := e.bp.AskMarkAgain(context.Background(), "R-p-8", askID); err != nil {
		t.Fatal(err)
	}
	if st := e.one(`SELECT status FROM asks WHERE id = '` + askID + `'`); st != "moot" || e.machine("R-p-8").State != blueprint.Checking {
		t.Fatalf("ask %s, state %s", st, e.machine("R-p-8").State)
	}
	if m := e.step("R-p-8", markEvent()); m.State != blueprint.HoldPrivacy || m.RepairRounds != 0 {
		t.Errorf("asked again: %+v", m)
	}
}
