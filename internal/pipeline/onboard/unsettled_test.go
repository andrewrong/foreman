package onboard

import (
	"context"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// A project whose latest self-check has an item failed or still unchecked (S2
// with no hygiene record, a failed S4) is listed with the item and its reason,
// so the daemon can route the stall at runtime, not only at startup (D-428).
// test:onboarding-unsettled-lists-runtime-self-check (D-428)
func TestOnboardingUnsettledListsRuntimeSelfCheck(t *testing.T) {
	ctx := context.Background()
	files := map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}
	o := admissionDB(t, clock.NewFake(time.Unix(1_800_000_000, 0)))
	for project, hy := range map[string]model.Hygiene{"unknown": {}, "clean": {Known: true, OK: true}} {
		if _, err := o.Check(ctx, admissionTarget(t, admissionProbe(treeOf(files), hy), project)); err != nil {
			t.Fatal(err)
		}
	}
	got := o.Unsettled()
	if d, ok := got["unknown"]; ok { // unchecked blocks nothing, so it is no stall (D-546)
		t.Errorf("unchecked hygiene is listed: %q", d)
	}
	if d, ok := got["clean"]; ok {
		t.Errorf("a passing project is listed: %q", d)
	}
}
