package blueprint

import (
	"slices"
	"testing"
)

func detail(s string) func(*Event) { return func(e *Event) { e.Detail = s } }
func release(s string) func(*Event) {
	return func(e *Event) { e.Release = s }
}

// infraInCoding is one infra end of a coder session, with the wait and the next
// dispatch that follow it while the requirement is not handed off.
func (r *run) infraInCoding(mut ...func(*Event)) Outcome {
	r.t.Helper()
	if r.m.State != Coding {
		r.do("deadline_passed")
		r.dispatch()
	}
	return r.do("infra", mut...)
}

func TestBlueprintSameInfraErrorHandsOffEarly(t *testing.T) {
	r := started(t)
	// run ids, counts and durations differ from run to run: still the same error
	r.infraInCoding(detail("run 1a2b3c4d: fetch failed after 31s"))
	r.infraInCoding(detail("run 99ffee00: fetch failed after 47s"))
	r.want(Waiting)
	r.infraInCoding(detail("run 0badc0de: fetch failed after 5s"))
	r.want(HandedOff)
	if r.m.Fault == "" {
		t.Fatal("an early hand-off is foreman's fault")
	}
}

func TestBlueprintDifferentInfraErrorsUseTheCap(t *testing.T) {
	for name, details := range map[string][]string{
		"all different": {"disk full", "fetch failed", "broken pipe", "no route"},
		"no text":       {"", "", "", ""},
		"interrupted":   {"a b", "a b", "other", "a b"},
	} {
		r := started(t)
		for _, d := range details {
			r.infraInCoding(detail(d))
			if r.m.State != Waiting {
				t.Fatalf("%s: handed off early at %q", name, d)
			}
		}
		r.infraInCoding(detail("last one"))
		r.want(HandedOff)
	}
	// a usable result in between ends the series
	r := started(t)
	r.infraInCoding(detail("x"))
	r.infraInCoding(detail("x"))
	r.do("deadline_passed")
	r.dispatch()
	r.toChecking()
	r.do("infra", detail("x"))
	r.want(Waiting)
}

func TestBlueprintFaultSources(t *testing.T) {
	r := started(t)
	r.do("silent")
	r.dispatch()
	r.do("silent")
	r.want(HandedOff)
	if r.m.Fault == "" {
		t.Fatal("silent twice is a foreman fault")
	}
	for _, event := range []string{"foreman_defect", "unexpected"} {
		r = started(t)
		r.do(event, detail("boom"))
		r.want(HandedOff)
		if r.m.Fault == "" {
			t.Fatalf("%s is a foreman fault", event)
		}
	}
	// a failure of the requirement itself is not
	if r = handedOff(t); r.m.Fault != "" {
		t.Fatalf("repair rounds used up is the requirement's: %q", r.m.Fault)
	}
}

func faultInCoding(t *testing.T, rel, text string) *run {
	r := started(t)
	r.do("unexpected", detail(text), release(rel))
	r.want(HandedOff)
	return r
}

func TestBlueprintNewReleaseResumesFaultOnce(t *testing.T) {
	r := faultInCoding(t, "v1", "boom")
	r.reject("new_release", release("v1"))
	r.reject("new_release", release(""))
	out := r.do("new_release", release("v2"))
	if out.RowID != "B111" || r.m.State != Queued || r.m.NextSession != "continue" {
		t.Fatalf("row %s state %s next %q", out.RowID, r.m.State, r.m.NextSession)
	}
	if r.m.Hold != "" || r.m.OpenAsk || r.m.Fault != "" || !slices.Contains(out.Effects, "release_hold") {
		t.Fatalf("the hand-off is over: hold %q ask %v fault %q %v", r.m.Hold, r.m.OpenAsk, r.m.Fault, out.Effects)
	}
	r.dispatch()
	r.do("unexpected", detail("boom"), release("v2"))
	if r.m.State != HandedOff || r.m.Fault != r.m.ResumedFault {
		t.Fatalf("the same error again is recognised: %q %q", r.m.Fault, r.m.ResumedFault)
	}
	r.reject("new_release", release("v2"))
	r.do("new_release", release("v3"))
	r.want(Queued)
	r.dispatch()
	r.do("unexpected", detail("other"), release("v3"))
	if r.m.Fault == r.m.ResumedFault {
		t.Fatal("a different error is not the same one")
	}
	r.reject("new_release", release("v2")) // each release resumes at most once, also after a rollback
}

func TestBlueprintNewReleaseResumesStageFaultToChecking(t *testing.T) {
	r := started(t)
	r.toChecking()
	r.do("unexpected", detail("boom"), release("v1"))
	out := r.do("new_release", release("v2"))
	if out.RowID != "B112" || r.m.State != Checking || !slices.Contains(out.Effects, "start_check") {
		t.Fatalf("row %s state %s %v", out.RowID, r.m.State, out.Effects)
	}
}

func TestBlueprintNewReleaseLeavesOwnerHandoffAlone(t *testing.T) {
	handedOff(t).reject("new_release", release("v2"))
}

// TestBlueprintSharedSignatureHandoffIsForemanFault: a check failure that hands
// off while another requirement's open hand-off carries the same signature is
// foreman's own fault (an environment the requirement did not break); without
// that second witness the same hand-off stays the requirement's (task 404).
func TestBlueprintSharedSignatureHandoffIsForemanFault(t *testing.T) {
	handOff := func(shared string) *run {
		r := started(t)
		r.toChecking()
		r.do("check_fail", sig("same"))
		r.dispatch()
		r.toChecking()
		r.do("check_fail", sig("same"), func(e *Event) { e.SharedWith = shared })
		r.want(HandedOff)
		return r
	}
	if r := handOff("R-other-1"); r.m.Fault == "" {
		t.Error("a hand-off on a signature another requirement is stuck on is not marked foreman's fault")
	}
	if r := handOff(""); r.m.Fault != "" {
		t.Errorf("an unshared hand-off was marked fault %q", r.m.Fault)
	}
}
