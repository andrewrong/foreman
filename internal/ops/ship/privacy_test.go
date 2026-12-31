package ship

import (
	"context"
	"strings"
	"testing"
)

// test:ship-own-gate (D-715): a run without a privacy gate publishes nothing.
func TestShipOwnGate(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/x", "b.txt", "x\n")
	r.Branches, r.NoDeploy, r.Privacy = []string{"task/x"}, true, nil
	before := must(t, r.remote, "for-each-ref")
	if code := r.Run(context.Background()); code != ExitGate {
		t.Errorf("exit %d:\n%s", code, r.out.String())
	}
	if after := must(t, r.remote, "for-each-ref"); after != before || !strings.Contains(r.out.String(), "no privacy gate") {
		t.Errorf("remote %q -> %q:\n%s", before, after, r.out.String())
	}
}
