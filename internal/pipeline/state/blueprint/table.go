package blueprint

import "strings"

// Row is one line of the blueprint table. Guard dimensions a row does not
// name match any value.
type Row struct {
	ID      string
	From    []string
	Event   string
	Guard   map[string]string
	To      string // a state, "resume_stage" or "same"
	Effects []string
}

// G is a guard assignment.
type G = map[string]string

func r(id, from, ev string, g G, to string, fx ...string) Row {
	return Row{ID: id, From: strings.Fields(from), Event: ev, Guard: g, To: to, Effects: fx}
}

const (
	holds   = "hold_turns hold_cost hold_review hold_env hold_guardrail"
	allLive = "queued test_planning coding checking reviewing ci_wait merging waiting " + holds + " handed_off"
	hs      = "handed_off"
)

// Table returns the blueprint table: the rows generated from Stages() plus the
// listed exceptions. It mirrors spec/design/state-machine.yaml by row ID
// (test:blueprint-spec-table-consistent).
func Table() []Row {
	return append(exceptionRows(), generatedRows()...)
}
