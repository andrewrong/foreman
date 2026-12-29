package onboard

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

func tsFiles() map[string]string {
	return map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}
}

// The pre-work stall note says the project's requirements will not start, so it
// lists a project only when dispatch is really blocked (D-546).
// test:onboarding-unsettled-matches-dispatch-gate (D-546)
func TestOnboardingUnsettledMatchesDispatchGate(t *testing.T) {
	ctx := context.Background()
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	noLock := map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x"}
	for project, files := range map[string]map[string]string{"failing": noLock, "clean": tsFiles()} {
		if _, err := o.Check(ctx, admissionTarget(t, admissionProbe(treeOf(files)), project)); err != nil {
			t.Fatal(err)
		}
	}
	if o.Served("failing") {
		t.Fatal("precondition: a failed S1 of a new project blocks dispatch")
	}
	got := o.Unsettled()
	if _, ok := got["failing"]; !ok {
		t.Errorf("a project whose dispatch is blocked is not listed: %v", got)
	}
	if _, ok := got["clean"]; ok {
		t.Errorf("a passing project is listed: %v", got)
	}
}
