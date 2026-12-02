package smcheck

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// BlueprintResult carries the counts of the blueprint section plus every
// distinct spec violation (D-223, D-226).
type BlueprintResult struct {
	States, Events, Rows int
	Errors               []string
}

// Summary is a one-line count of what was checked.
func (r BlueprintResult) Summary() string {
	return fmt.Sprintf("blueprint states=%d events=%d rows=%d", r.States, r.Events, r.Rows)
}

type bpRow struct {
	ID      string            `yaml:"id"`
	From    []string          `yaml:"from"`
	Event   string            `yaml:"event"`
	Guard   map[string]string `yaml:"guard"`
	To      string            `yaml:"to"`
	Effects []string          `yaml:"effects"`
}

type bpDoc struct {
	Blueprint struct {
		States struct {
			Initial     string   `yaml:"initial"`
			NonTerminal []string `yaml:"non_terminal"`
			Terminal    []string `yaml:"terminal"`
		} `yaml:"states"`
		Events     map[string][]string       `yaml:"events"`
		GuardEnums map[string][]string       `yaml:"guard_enums"`
		Caps       map[string]map[string]any `yaml:"caps"`
		Table      []bpRow                   `yaml:"table"`
	} `yaml:"blueprint"`
}

type bpCheck struct {
	d      bpDoc
	states []string
	events []string
	errs   []string
}

func (c *bpCheck) errorf(f string, a ...any) {
	if s := fmt.Sprintf(f, a...); !slices.Contains(c.errs, s) {
		c.errs = append(c.errs, s)
	}
}

// CheckBlueprint checks the blueprint section of state-machine.yaml: ids,
// declared states, events and guard values, no two rows that can both match,
// every state and event used, terminal states closed, every state reachable
// from the initial one and able to reach a terminal state, and every counter
// that is incremented has a cap. A non-nil error means the input is unusable.
func CheckBlueprint(stateMachineYAML []byte) (BlueprintResult, error) {
	var c bpCheck
	if err := yaml.Unmarshal(stateMachineYAML, &c.d); err != nil {
		return BlueprintResult{}, fmt.Errorf("state-machine.yaml blueprint: %w", err)
	}
	b := c.d.Blueprint
	if len(b.Table) == 0 || b.States.Initial == "" {
		return BlueprintResult{}, fmt.Errorf("state-machine.yaml has no blueprint table")
	}
	c.states = append([]string{b.States.Initial}, b.States.NonTerminal...)
	c.states = append(c.states, b.States.Terminal...)
	for _, v := range b.Events {
		c.events = append(c.events, v...)
	}
	sort.Strings(c.events)
	c.rowShape()
	c.noOverlap()
	c.usage()
	c.graph()
	c.counters()
	return BlueprintResult{States: len(c.states), Events: len(c.events), Rows: len(b.Table), Errors: c.errs}, nil
}

// target accepts a declared state, resume_stage (back to the recorded stage)
// and same (the row keeps the state).
func (c *bpCheck) target(to string) bool {
	return to == "resume_stage" || to == "same" || slices.Contains(c.states, to)
}

func (c *bpCheck) rowShape() {
	seen := map[string]bool{}
	for _, r := range c.d.Blueprint.Table {
		if seen[r.ID] {
			c.errorf("%s: duplicate row id", r.ID)
		}
		seen[r.ID] = true
		if !slices.Contains(c.events, r.Event) {
			c.errorf("%s: undeclared event %q", r.ID, r.Event)
		}
		if !c.target(r.To) {
			c.errorf("%s: undeclared target %q", r.ID, r.To)
		}
		for _, f := range r.From {
			if !slices.Contains(c.states, f) {
				c.errorf("%s: undeclared source state %q", r.ID, f)
			}
			if slices.Contains(c.d.Blueprint.States.Terminal, f) {
				c.errorf("%s: row leaves terminal state %q", r.ID, f)
			}
		}
		for dim, v := range r.Guard {
			if !slices.Contains(c.d.Blueprint.GuardEnums[dim], v) {
				c.errorf("%s: guard %s=%s is not in guard_enums", r.ID, dim, v)
			}
		}
	}
}

// noOverlap reports two rows of one (state, event) that match one assignment.
func (c *bpCheck) noOverlap() {
	for _, st := range c.states {
		for _, ev := range c.events {
			var rows []bpRow
			for _, r := range c.d.Blueprint.Table {
				if r.Event == ev && slices.Contains(r.From, st) {
					rows = append(rows, r)
				}
			}
			for i := range rows {
				for j := i + 1; j < len(rows); j++ {
					if compatible(rows[i].Guard, rows[j].Guard) {
						c.errorf("%s and %s overlap in %s/%s", rows[i].ID, rows[j].ID, st, ev)
					}
				}
			}
		}
	}
}

// compatible is true when no dimension has two different values.
func compatible(a, b map[string]string) bool {
	for k, v := range a {
		if w, ok := b[k]; ok && w != v {
			return false
		}
	}
	return true
}

func (c *bpCheck) usage() {
	usedEv, usedFrom := map[string]bool{}, map[string]bool{}
	for _, r := range c.d.Blueprint.Table {
		usedEv[r.Event] = true
		for _, f := range r.From {
			usedFrom[f] = true
		}
	}
	for _, e := range c.events {
		if !usedEv[e] {
			c.errorf("event %s has no row", e)
		}
	}
	for _, s := range c.states {
		if !usedFrom[s] && !slices.Contains(c.d.Blueprint.States.Terminal, s) {
			c.errorf("state %s has no row leaving it", s)
		}
	}
}

// edges lists the successor states of s; resume_stage can lead to any state
// a row sets as resume_stage, to queued, or to a work stage.
func (c *bpCheck) edges(s string) []string {
	var out []string
	for _, r := range c.d.Blueprint.Table {
		if !slices.Contains(r.From, s) {
			continue
		}
		switch r.To {
		case "resume_stage":
			out = append(out, "queued", "checking", "reviewing", "ci_wait", "merging")
		case "same":
			out = append(out, s)
		default:
			out = append(out, r.To)
		}
	}
	return out
}

func (c *bpCheck) graph() {
	reach := map[string]bool{c.d.Blueprint.States.Initial: true}
	queue := []string{c.d.Blueprint.States.Initial}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		for _, n := range c.edges(s) {
			if !reach[n] {
				reach[n] = true
				queue = append(queue, n)
			}
		}
	}
	for _, s := range c.states {
		if !reach[s] {
			c.errorf("state %s is unreachable from %s", s, c.d.Blueprint.States.Initial)
		}
		if !c.leadsToTerminal(s) {
			c.errorf("state %s cannot reach a terminal state", s)
		}
	}
}

func (c *bpCheck) leadsToTerminal(from string) bool {
	seen := map[string]bool{from: true}
	queue := []string{from}
	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]
		if slices.Contains(c.d.Blueprint.States.Terminal, s) {
			return true
		}
		for _, n := range c.edges(s) {
			if !seen[n] {
				seen[n] = true
				queue = append(queue, n)
			}
		}
	}
	return false
}

// counters requires a cap for every inc: effect.
func (c *bpCheck) counters() {
	for _, r := range c.d.Blueprint.Table {
		for _, e := range r.Effects {
			name, ok := strings.CutPrefix(e, "inc:")
			if !ok {
				continue
			}
			if _, has := c.d.Blueprint.Caps[name]; !has {
				c.errorf("%s: counter %s has no cap", r.ID, name)
			}
		}
	}
}
