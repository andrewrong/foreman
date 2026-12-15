package blueprint

import "testing"

// test:blueprint-handoff-class (D-454 1): every hand-off carries the class of
// its cause, set by the event that caused it from signals the machine already
// has; whatever is not recognised goes to the owner.
func TestBlueprintHandoffClass(t *testing.T) {
	failTwice := func(r *run, last func(*Event)) {
		r.toChecking()
		r.do("check_fail", sig("a"))
		r.dispatch()
		r.toChecking()
		r.do("check_fail", sig("b"))
		r.dispatch()
		r.toChecking()
		r.do("check_fail", sig("c"), last)
	}
	cases := []struct {
		name string
		want string
		run  func(r *run)
	}{
		{"acceptance finding keeps failing", ClassRequirement, func(r *run) { failTwice(r, func(*Event) {}) }},
		{"mechanical acceptance mismatch", ClassForeman, func(r *run) { failTwice(r, func(e *Event) { e.Mechanical = true }) }},
		{"same failure on another requirement", ClassForeman, func(r *run) { failTwice(r, func(e *Event) { e.SharedWith = "R-x-1" }) }},
		{"spec conflict", ClassRequirement, func(r *run) { r.do("spec_conflict") }},
		{"foreman defect", ClassForeman, func(r *run) { r.do("foreman_defect") }},
		{"unexpected event", ClassForeman, func(r *run) { r.do("unexpected") }},
		{"silent twice", ClassForeman, func(r *run) {
			r.do("silent")
			r.dispatch()
			r.do("silent")
		}},
		{"bad result at the cap", ClassForeman, func(r *run) {
			for range 2 {
				r.do("bad_result")
				r.dispatch()
			}
			r.do("bad_result")
		}},
		{"access request unanswered", ClassOwner, func(r *run) {
			r.do("access_request")
			r.do("deadline_passed")
		}},
	}
	for _, c := range cases {
		r := started(t)
		c.run(r)
		if r.m.State != HandedOff {
			t.Fatalf("%s: state %s, want handed_off", c.name, r.m.State)
		}
		if r.m.HandoffClass != c.want {
			t.Errorf("%s: class %q, want %q", c.name, r.m.HandoffClass, c.want)
		}
	}
}

// A requirement that is resumed and handed off again is classified again, and
// leaving hand-off clears the class.
func TestBlueprintHandoffClassFollowsTheCurrentHandoff(t *testing.T) {
	r := handedOff(t)
	if r.m.HandoffClass != ClassRequirement {
		t.Fatalf("class %q, want requirement", r.m.HandoffClass)
	}
	r.do("owner_continue", func(e *Event) { e.Head = "h10" })
	if r.m.HandoffClass != "" {
		t.Fatalf("class %q after leaving hand-off", r.m.HandoffClass)
	}
}
