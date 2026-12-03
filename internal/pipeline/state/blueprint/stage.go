package blueprint

import (
	"fmt"
	"slices"
)

// The pipeline is an ordered list of stages (D-246). Each stage states what it
// reads and produces, which session line a retry resumes, which counter bounds
// it and where a non-linear edge goes. The transitions every stage shares are
// written once, in rows(): ok goes to the next stage in the list, a failure
// goes back to the same stage and session with the failure as feedback, a stage
// over its cap is handed off, and the owner's retry re-enters the stage.
// Inserting a stage is one definition in Stages().

// Failure is what a stage's verification found, kept structured so the feedback
// the next attempt reads is the failing gate and its output, not a flag and a
// string.
type Failure struct {
	Gate      string    // the gate that failed: red_check, only_tests, result, ...
	Signature string    // stable id of this failure; the same signature twice means no progress
	Log       string    // what the gate printed, redacted
	Items     []Finding // review-style items, when the gate has them
}

// Stage is one typed stage: I is what it is handed, O what it produces. Run does
// the deterministic part (context, tests, validation, commit checks); Verify
// judges its output. A stage with a Role calls a model only inside Run.
type Stage[I, O any] struct {
	Name       string // the machine state while the stage runs
	Role       string // the run role that does the model part; empty when the program does it all
	Model      bool   // the stage runs a model session, so cost is checked before it starts (D-223 cost guard)
	Queued     bool   // entered through the queue and dispatch (lease, deps, cost) rather than directly
	SessionKey string // the session line a retry resumes: coder | author
	Mode       string // next_session value the previous stage's ok sets to enter this queued stage
	CounterKey string // the stage's own retry counter; empty: the shared repair_rounds
	Enter      []string
	Ok         *OkEdge
	Fail       *FailEdge
	Counted    []CountedEdge
	// Rejects are the non-linear edges: an event of this stage that sends work to
	// another stage rather than the next one.
	Rejects map[string]Reject
	Run     func(I) (O, *Failure)
	Verify  func(O) *Failure
}

// OkEdge is the event that ends the stage successfully.
type OkEdge struct {
	Event   string
	Effects []string // run before the next stage's Enter effects
}

// FailEdge is the event that sends the stage back to itself with the failure.
type FailEdge struct {
	Event    string
	Findings string // the data effect that writes the failure for the next attempt
	Mode     string // next_session value of the retry: repair resumes the session line with the failure
}

// CountedEdge is an event with a counter: below the cap it does To with Effects,
// at the cap the requirement is handed off.
type CountedEdge struct {
	Event   string
	To      string
	Effects []string
}

// Reject is a non-linear edge. The feedback is written for Target's session and
// the counter of Target is reset when ResetsCounter is set.
type Reject struct {
	Target        string // stage that receives the work
	Findings      string // effect that writes the feedback
	Mode          string // next_session value that re-enters Target's session
	ResetsCounter bool
}

// StageDef is a Stage with its type parameters erased for the registry.
type StageDef struct {
	Name, Role, SessionKey, Mode, CounterKey string
	Model, Queued                            bool
	Enter                                    []string
	Ok                                       *OkEdge
	Fail                                     *FailEdge
	Counted                                  []CountedEdge
	Rejects                                  map[string]Reject
	Run                                      func(any) (any, *Failure)
	Verify                                   func(any) *Failure
}

// Define erases the type parameters of s. A stage's Run and Verify are called with
// the wrong type only through a programming error, which panics in the cast.
func Define[I, O any](s Stage[I, O]) StageDef {
	d := StageDef{Name: s.Name, Role: s.Role, SessionKey: s.SessionKey, Mode: s.Mode, CounterKey: s.CounterKey,
		Model: s.Model, Queued: s.Queued, Enter: s.Enter, Ok: s.Ok, Fail: s.Fail, Counted: s.Counted, Rejects: s.Rejects}
	if s.Run != nil {
		d.Run = func(in any) (any, *Failure) { return s.Run(in.(I)) }
	}
	if s.Verify != nil {
		d.Verify = func(out any) *Failure { return s.Verify(out.(O)) }
	}
	return d
}

// legacyIDs keeps the names the spec and the tests already use for generated
// rows. Rows not listed here are named <stage>.<event>.<n>.
func legacyIDs() map[string]string {
	return map[string]string{
		"coding.coder_ok.1":          "B20",
		"coding.bad_result.1":        "B21",
		"coding.bad_result.2":        "B22",
		"coding.coder_env_blocked.1": "B23",
		"coding.coder_env_blocked.2": "B24",
		"coding.infra.1":             "B27",
		"coding.infra.2":             "B28",
		"coding.silent.1":            "B29",
		"coding.silent.2":            "B30",
		"coding.access_request.1":    "B31",
		"coding.access_request.2":    "B32",
		"checking.check_pass.1":      "B40",
		"checking.check_pass.2":      "B41",
		"checking.check_fail.1":      "B42",
		"checking.check_fail.2":      "B43",
		"checking.check_fail.3":      "B44",
		"checking.infra.1":           "B45",
		"checking.infra.2":           "B46",
		"reviewing.review_approve.1": "B50",
		"reviewing.review_changes.1": "B51",
		"reviewing.review_changes.2": "B52",
		"reviewing.review_changes.3": "B53",
		"reviewing.infra.1":          "B56",
		"reviewing.infra.2":          "B57",
	}
}

// rows generates the table rows of the stage at index i of stages.
func rows(stages []StageDef, i int) []Row {
	s := stages[i]
	var next *StageDef
	if i+1 < len(stages) {
		next = &stages[i+1]
	}
	n := map[string]int{}
	add := func(out *[]Row, ev string, g G, to string, fx ...string) {
		n[ev]++
		id := fmt.Sprintf("%s.%s.%d", s.Name, ev, n[ev])
		if l, ok := legacyIDs()[id]; ok {
			id = l
		}
		*out = append(*out, Row{ID: id, From: []string{s.Name}, Event: ev, Guard: g, To: to, Effects: fx})
	}
	var out []Row
	if s.Ok != nil && next != nil {
		okRows(&out, add, s, *next)
	}
	if s.Fail != nil {
		failRows(&out, add, s)
	}
	for _, c := range s.Counted {
		add(&out, c.Event, G{"counter": "below"}, c.To, c.Effects...)
		add(&out, c.Event, G{"counter": "at_cap"}, HandedOff, "notify_handoff")
	}
	for _, ev := range slices.Sorted(mapKeys(s.Rejects)) {
		r := s.Rejects[ev]
		fx := []string{r.Findings, "set:next_session=" + r.Mode}
		if r.ResetsCounter {
			fx = append(fx, "reset:"+findStage(stages, r.Target).CounterKey)
		}
		add(&out, ev, nil, Queued, fx...)
	}
	return out
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

func findStage(stages []StageDef, name string) StageDef {
	for _, s := range stages {
		if s.Name == name {
			return s
		}
	}
	panic("blueprint: reject targets unknown stage " + name)
}

type adder func(out *[]Row, ev string, g G, to string, fx ...string)

// okRows: ok goes to the next stage; when that stage starts a model session the
// cost is checked first and an over-cap requirement waits for the owner.
func okRows(out *[]Row, add adder, s, next StageDef) {
	to := next.Name
	enter := next.Enter
	if next.Queued {
		to, enter = Queued, []string{"set:next_session=" + next.Mode}
	}
	fx := append(slices.Clone(s.Ok.Effects), enter...)
	if !next.Model {
		add(out, s.Ok.Event, nil, to, fx...)
		return
	}
	add(out, s.Ok.Event, G{"cost": "ok"}, to, fx...)
	add(out, s.Ok.Event, G{"cost": "over"}, HoldCost, "req_hold:owner:cost", "set:resume_stage="+next.Name, "create_owner_ask")
}

// failRows: a failure goes back to the same stage. With the shared repair_rounds
// counter a repeated failure signature is handed off at once (D-138); with the
// stage's own counter the cap alone decides.
func failRows(out *[]Row, add adder, s StageDef) {
	f := s.Fail
	if s.CounterKey == "" {
		add(out, f.Event, G{"rounds": "below", "repeat": "new"}, Queued, "inc:repair_rounds", f.Findings, "set:next_session="+f.Mode)
		add(out, f.Event, G{"rounds": "below", "repeat": "seen"}, HandedOff, f.Findings, "notify_handoff")
		add(out, f.Event, G{"rounds": "at_cap"}, HandedOff, f.Findings, "notify_handoff")
		return
	}
	add(out, f.Event, G{"counter": "below"}, Queued, "inc:"+s.CounterKey, f.Findings, "set:next_session="+f.Mode)
	add(out, f.Event, G{"counter": "at_cap"}, HandedOff, f.Findings, "notify_handoff")
}
