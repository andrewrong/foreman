package smcheck

import (
	"slices"
	"strings"
)

// siblings lists the rows that leave state from on event ev.
func (c *bpCheck) siblings(from, ev string) []bpRow {
	var out []bpRow
	for _, r := range c.d.Blueprint.Table {
		if r.Event == ev && slices.Contains(r.From, from) {
			out = append(out, r)
		}
	}
	return out
}

// ownerStop is true for a target that stops and tells the owner.
func ownerStop(to string) bool {
	return strings.HasPrefix(to, "hold_") || to == "handed_off"
}

// counters requires, for every inc: effect, a cap entry and a row at the cap
// that leads to an owner hold; a counter whose caps entry says exit: stay
// (a reminder) is exempt from the second part.
func (c *bpCheck) counters() {
	for _, r := range c.d.Blueprint.Table {
		for _, e := range r.Effects {
			name, ok := strings.CutPrefix(e, "inc:")
			if !ok {
				continue
			}
			cp, has := c.d.Blueprint.Caps[name]
			if !has {
				c.errorf("%s: counter %s has no cap", r.ID, name)
				continue
			}
			if cp["exit"] == "stay" {
				continue
			}
			for _, from := range r.From {
				if !c.hasCapExit(from, r.Event) {
					c.errorf("%s: counter %s has no at_cap row to an owner hold in %s/%s", r.ID, name, from, r.Event)
				}
			}
		}
	}
}

func (c *bpCheck) hasCapExit(from, ev string) bool {
	for _, s := range c.siblings(from, ev) {
		for _, v := range s.Guard {
			if v == "at_cap" && ownerStop(s.To) {
				return true
			}
		}
	}
	return false
}

// sessionStarts requires every row that starts a coder or reviewer session
// to be guarded by cost: ok and to have a cost: over sibling to hold_cost,
// and keeps the recorded resume stage from skipping that guard (D-228).
func (c *bpCheck) sessionStarts() {
	for _, r := range c.d.Blueprint.Table {
		starts := r.To == "coding" || r.To == "reviewing"
		for _, e := range r.Effects {
			if strings.HasPrefix(e, "create_run:coder") || strings.HasPrefix(e, "create_run:reviewer") {
				starts = true
			}
			if e == "set:resume_stage=reviewing" && r.To != "hold_cost" {
				c.errorf("%s: set:resume_stage=reviewing outside a hold_cost row resumes a session without a cost check", r.ID)
			}
		}
		if !starts {
			continue
		}
		if r.Guard["cost"] != "ok" {
			c.errorf("%s: starts a session without a cost: ok guard", r.ID)
			continue
		}
		for _, from := range r.From {
			if !c.hasCostOver(r, from) {
				c.errorf("%s: no cost: over sibling to hold_cost in %s/%s", r.ID, from, r.Event)
			}
		}
	}
}

func (c *bpCheck) hasCostOver(r bpRow, from string) bool {
	for _, s := range c.siblings(from, r.Event) {
		if s.Guard["cost"] == "over" && s.To == "hold_cost" && compatible(r.Guard, withoutCost(s.Guard)) {
			return true
		}
	}
	return false
}

// withoutCost drops the cost dimension so a cost: ok row and its cost: over
// sibling compare on the remaining guards.
func withoutCost(g map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range g {
		if k != "cost" {
			out[k] = v
		}
	}
	return out
}
