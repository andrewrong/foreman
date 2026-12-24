package gate

import (
	"context"
	"strings"
	"testing"
)

// test:ship-gate-slow-verdicts (D-519): the slow gate prints one PASS, FAIL or
// SKIP line per sub-gate, so a pre-flight check shows which one broke.
func TestShipGateSlowVerdicts(t *testing.T) {
	r := newRepo(t)
	in := r.branch("task/v", "v", map[string]string{"a/v.go": "package a\n\nfunc V() int { return 7 }\n"})
	r.merge(in)
	ctx := context.Background()

	r.g.Config.DeadcodeBin = stubDeadcode(t, "echo 'a/v.go:3:6: unreachable func: V'")
	err := r.g.Slow(ctx, in)
	if err == nil {
		t.Fatalf("new dead func must fail the slow gate:\n%s", r.out)
	}
	out := r.out.String()
	for _, want := range []string{"gate deadcode: FAIL", "gate advisor: SKIP", "gate srt: SKIP"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	if strings.Contains(out, "gate tests") {
		t.Errorf("the slow gate no longer re-runs relevant tests (D-604):\n%s", out)
	}

	r.out.Reset()
	r.g.Config.DeadcodeBin = stubDeadcode(t, "")
	if err := r.g.Slow(ctx, in); err != nil {
		t.Fatalf("clean slow gate: %v\n%s", err, r.out)
	}
	if out := r.out.String(); !strings.Contains(out, "gate deadcode: PASS") || strings.Contains(out, "FAIL") {
		t.Errorf("clean run:\n%s", out)
	}
}
