package smcheck

import (
	"slices"

	"go.yaml.in/yaml/v3"
)

// Outcome totality (Step 1 of the state-machine totality work): every active
// configuration must say what happens for each outcome class a Run or a
// handler can have. A class is a set of events declared in the YAML
// (dims.outcome_classes); a configuration with no non-ignored row for any
// event of a class is a hole unless no_outcome lists it with a reason, and a
// listed exemption that no longer matches a hole is an error, so closing a
// hole forces the exemption out.

// Class is one dims.outcome_classes entry.
type Class struct {
	Name   string
	Events []string
}

// NoOutcome is one no_outcome entry: either a from-pattern (the shape of a
// step_table from) with classes, or the ids of rows whose deadline sender is
// pending.
type NoOutcome struct {
	From    Row
	Classes []string
	Rows    []string
	Reason  string
}

func (n *NoOutcome) UnmarshalYAML(node *yaml.Node) error {
	var raw struct {
		From struct {
			State, Types, Stages strs
			Reason               string
		}
		Classes []string
		Rows    []string
		Reason  string
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	f := raw.From
	*n = NoOutcome{Row{States: f.State, Reason: f.Reason, Types: f.Types, Stages: f.Stages}, raw.Classes, raw.Rows, raw.Reason}
	return nil
}

func (s *Spec) normalizeOutcome() {
	for i := range s.NoOutcome {
		n := &s.NoOutcome[i]
		if n.From.States == nil {
			n.From.States = strs(s.States)
		}
		if n.From.Types == nil {
			n.From.Types = strs{"all"}
		}
		n.From.Types, n.From.Stages = s.expand(n.From.Types), allOrNil(n.From.Stages)
	}
}

// exempt reports whether a no_outcome entry covers (cf, class).
func (n *NoOutcome) covers(cf Config, class string) bool {
	return len(n.Rows) == 0 && slices.Contains(n.Classes, class) && rowMatches(&n.From, cf)
}

func (c *checker) classOf(ev string) (string, bool) {
	for _, cl := range c.Classes {
		if slices.Contains(cl.Events, ev) {
			return cl.Name, true
		}
	}
	return "", false
}

// totality runs the class checks.
func (c *checker) totality() {
	if len(c.Classes) == 0 {
		return
	}
	c.classMembership()
	used := map[int]bool{}
	for _, cf := range c.Configs {
		if !active(cf.State) {
			continue
		}
		for _, cl := range c.Classes {
			c.classOutcome(cf, cl, used)
		}
	}
	for i, n := range c.NoOutcome {
		if len(n.Rows) == 0 && !used[i] {
			c.errorf("unused no_outcome entry: %s %v (%s)", n.From.States, n.Classes, n.Reason)
		}
		if n.Reason == "" {
			c.errorf("no_outcome entry without a reason: %v", n.Classes)
		}
	}
}

// classMembership: every event is in exactly one class.
func (c *checker) classMembership() {
	seen := map[string]string{}
	for _, cl := range c.Classes {
		for _, ev := range cl.Events {
			if prev, dup := seen[ev]; dup {
				c.errorf("event in two outcome classes: %s (%s, %s)", ev, prev, cl.Name)
			}
			seen[ev] = cl.Name
			if !slices.Contains(c.Events, ev) {
				c.errorf("outcome class %s names an unknown event: %s", cl.Name, ev)
			}
		}
	}
	for _, ev := range c.Events {
		if _, ok := seen[ev]; !ok {
			c.errorf("event without an outcome class: %s", ev)
		}
	}
}

// classOutcome checks one configuration against one class.
func (c *checker) classOutcome(cf Config, cl Class, used map[int]bool) {
	has := slices.ContainsFunc(c.xrows, func(r Row) bool {
		return slices.Contains(cl.Events, r.Event) && rowMatches(&r, cf)
	})
	hit := slices.IndexFunc(c.NoOutcome, func(n NoOutcome) bool { return n.covers(cf, cl.Name) })
	if hit >= 0 {
		used[hit] = true
	}
	switch {
	case !has && hit < 0:
		c.errorf("no outcome: %s class=%s", cf, cl.Name)
	case has && hit >= 0:
		c.errorf("stale no_outcome: %s class=%s has a row", cf, cl.Name)
	}
}

// deadlines requires a deadline_passed row for every declared deadline and a
// declared sender on every such row; a sender that is "pending" must be
// listed in no_outcome.rows (and only those).
func (c *checker) deadlines() {
	if len(c.Classes) == 0 {
		return
	}
	bounded := func(w WaitingReason) bool { return w.Deadline != "" && w.Deadline != "none_bounded" }
	for _, cf := range c.Configs {
		// running has no deadline_passed row (D-153): a session is bounded by the silence watchdog,
		// the check and merge handlers by their handler timeouts (D-151).
		need := cf.State == "queued"
		for _, w := range c.WaitingReasons {
			if cf.State == "waiting" && w.Name == cf.Reason && bounded(w) {
				need = true
			}
		}
		if need && !slices.ContainsFunc(c.xrows, func(r Row) bool { return r.Event == "deadline_passed" && rowMatches(&r, cf) }) {
			c.errorf("no deadline_passed row: %s", cf)
		}
	}
	pending := map[string]bool{}
	for _, n := range c.NoOutcome {
		for _, id := range n.Rows {
			pending[id] = true
		}
	}
	check := func(id, event, sender string) {
		if event != "deadline_passed" {
			return
		}
		switch {
		case sender == "":
			c.errorf("deadline_passed row without sender: %s", id)
		case sender == "pending" && !pending[id]:
			c.errorf("pending deadline sender not listed in no_outcome: %s", id)
		case sender != "pending" && pending[id]:
			c.errorf("no_outcome lists a row whose sender is wired: %s (%s)", id, sender)
		}
		delete(pending, id)
	}
	for _, r := range c.Rows {
		check(r.ID, r.Event, r.Sender)
	}
	for _, r := range c.HoldRows {
		check(r.ID, r.Event, r.Sender)
	}
	for id := range pending {
		c.errorf("no_outcome lists an unknown deadline row: %s", id)
	}
}
