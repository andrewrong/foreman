package blueprint

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// specRow is one row of the blueprint table as the spec YAML states it. It is
// parsed here independently of Table, so the tests compare two sources.
type specRow struct {
	ID      string            `yaml:"id"`
	From    []string          `yaml:"from"`
	Event   string            `yaml:"event"`
	Guard   map[string]string `yaml:"guard"`
	To      string            `yaml:"to"`
	Effects []string          `yaml:"effects"`
}

type specDoc struct {
	Blueprint struct {
		States struct {
			NonTerminal []string `yaml:"non_terminal"`
			Terminal    []string `yaml:"terminal"`
		} `yaml:"states"`
		Events     map[string][]string `yaml:"events"`
		GuardEnums map[string][]string `yaml:"guard_enums"`
		Table      []specRow           `yaml:"table"`
	} `yaml:"blueprint"`
}

func loadSpec(t *testing.T) specDoc {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "spec", "design", "state-machine.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var d specDoc
	if err := yaml.Unmarshal(b, &d); err != nil {
		t.Fatal(err)
	}
	if len(d.Blueprint.Table) < 60 {
		t.Fatalf("spec table parsed to %d rows", len(d.Blueprint.Table))
	}
	return d
}

func (d specDoc) states() []string {
	s := append([]string{Drafted}, d.Blueprint.States.NonTerminal...)
	return append(s, d.Blueprint.States.Terminal...)
}

func (d specDoc) events() []string {
	var all []string
	for _, v := range d.Blueprint.Events {
		all = append(all, v...)
	}
	sort.Strings(all)
	return all
}

// rowsFor lists the spec rows of one (state, event).
func (d specDoc) rowsFor(state, event string) []specRow {
	var rs []specRow
	for _, r := range d.Blueprint.Table {
		if r.Event == event && slices.Contains(r.From, state) {
			rs = append(rs, r)
		}
	}
	return rs
}

// counterName is the counter a "counter" guard refers to for (state, event).
func counterName(state, event string) string {
	switch event {
	case "suite_unproven":
		return "suite_rechecks"
	case "mark_needs_owner":
		return "mark_rounds"
	case "bad_result":
		return "bad_result"
	case "plan_fail", "plan_max_turns":
		return "plan_rounds"
	case "coder_env_blocked":
		return "env_blocks"
	case "coder_objection":
		return "objections"
	case "infra":
		return "infra"
	case "silent":
		return "silent"
	case "access_request":
		return "access_requests"
	case "base_moved":
		return "base_moves"
	case "ci_fail":
		return "ci_extra_round" // D-304
	case "deadline_passed":
		return "ci_never"
	case "ci_progress":
		if state == Merging {
			return "merge_waits"
		}
		return "ci_extensions"
	}
	return ""
}

// scenario builds a Machine and Event whose guards have exactly the values in g
// (dimensions not in g keep the benign default). It sets raw fields only; it
// does not call the guard evaluation of Decide.
func scenario(state, event string, g map[string]string) (Machine, Event) {
	m := New()
	m.State, m.Branch, m.ResumeStage = state, "br", "reviewing"
	m.SessionIDs, m.HandoffHead, m.Reason = []string{"s1"}, "h1", "deps"
	if state == Coding {
		m.Active = "s1"
	}
	if strings.HasPrefix(state, "hold_") {
		m.Hold, m.OpenAsk = strings.TrimPrefix(state, "hold_"), true
	}
	if event == "owner_revise" { // B121 takes only a bundle hand-off the window may resubmit (D-713)
		m.PartsTotal, m.HandoffClass = 2, ClassRequirement
	}
	ev := Event{Name: event, SessionID: "s2", Reason: "why", Head: "h2", Signature: "sig", Turns: 10, Branch: "br"}
	if v, ok := g["source"]; ok { // first: the counter guard of ci_fail depends on it (D-449)
		applyGuard(&m, &ev, "source", v)
	}
	for dim, v := range g {
		if dim != "source" {
			applyGuard(&m, &ev, dim, v)
		}
	}
	return m, ev
}

// applyGuard sets the raw fields that make one guard dimension have value v.
func applyGuard(m *Machine, ev *Event, dim, v string) {
	switch dim {
	case "cost":
		m.CostByRole["coder"] = 1
		if v == "over" { // over after the automatic first raise (D-299)
			m.CostRaises = 1
			m.CostByRole["coder"] = m.CostCap + 1
		}
	case "deps":
		ev.DepsDone = v == "done"
	case "lease":
		ev.LeaseOK = v == "ok"
	case "rounds":
		if v == "at_cap" {
			m.RepairRounds = RepairCap
		}
	case "repeat":
		if v == "seen" {
			m.Signatures = []string{"sig"}
			m.RepairRounds = max(m.RepairRounds, 1)
		}
	case "turns":
		if v == "at_ceiling" {
			m.Turns = 95
		}
	case "counter":
		if v == "at_cap" {
			name := counterName(m.State, ev.Name)
			if ev.Name == "ci_fail" && ev.BaseRed {
				name = "base_red_waits" // D-449
			}
			m.Counters[name] = Cap(name)
		}
	case "source":
		ev.BaseRed, ev.CIQuota = v == "base", v == "quota"
	case "reason":
		m.Reason = v
	case "amount":
		m.CostRaises = 1
		m.CostByRole["coder"] = m.CostCap + 1
		ev.Amount = 3
		if v == "raises" {
			ev.Amount = 20
		}
	case "granted":
		if v == "already" {
			m.ApprovedSHA = ev.Head
		}
	case "branch":
		if v == "unchanged" {
			ev.Head = "h1"
		}
	case "plan":
		m.Plan = v
	case "from":
		m.HandoffFrom = Checking
		if v == "coding" {
			m.HandoffFrom = Coding
		}
		m.HandoffConflict = v == "conflict"
		m.HandoffPublished = v == "published"
	case "fault":
		m.Fault, m.FaultRelease, ev.Release = "unexpected|k", "v1", "v2"
		if v == "held" {
			ev.Release = "v1"
		}
	case "parts":
		if v == "more" {
			m.PartsTotal = 2
		}
	case "reminded":
		if v == "yes" {
			m.Counters["hold_reminders"] = 1
		}
	}
}

func snapshot(t *testing.T, m Machine) string {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// combo is one (state, event, guard assignment) with the spec's verdict.
type combo struct {
	State, Event string
	Guard        map[string]string
	Want         *specRow // nil = must be rejected
}

// guardDims lists the guard dimensions the rows mention, sorted.
func guardDims(rows []specRow) []string {
	var dims []string
	for _, r := range rows {
		for k := range r.Guard {
			if !slices.Contains(dims, k) {
				dims = append(dims, k)
			}
		}
	}
	sort.Strings(dims)
	return dims
}

// crossAssignments returns every assignment of the dims to their enum values.
func (d specDoc) crossAssignments(dims []string) []map[string]string {
	assigns := []map[string]string{{}}
	for _, dim := range dims {
		var next []map[string]string
		for _, a := range assigns {
			for _, v := range d.Blueprint.GuardEnums[dim] {
				b := map[string]string{dim: v}
				for k, x := range a {
					b[k] = x
				}
				next = append(next, b)
			}
		}
		assigns = next
	}
	return assigns
}

// matchRow returns the last row whose guards all equal the assignment, or nil.
func matchRow(rows []specRow, a map[string]string) *specRow {
	var hit *specRow
	for i, r := range rows {
		ok := true
		for k, v := range r.Guard {
			ok = ok && a[k] == v
		}
		if ok {
			hit = &rows[i]
		}
	}
	return hit
}

// allCombos enumerates every (state, event) pair crossed with every value of the
// guard dimensions the spec rows of that pair mention.
func allCombos(d specDoc) []combo {
	var out []combo
	for _, st := range d.states() {
		for _, ev := range d.events() {
			rows := d.rowsFor(st, ev)
			for _, a := range d.crossAssignments(guardDims(rows)) {
				out = append(out, combo{State: st, Event: ev, Guard: a, Want: matchRow(rows, a)})
			}
		}
	}
	return out
}

func sameEffects(got, want []string) bool {
	return len(got) >= len(want) && slices.Equal(got[:len(want)], want)
}
