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

// test:ship-git-ignores-replace-refs (D-721): both ways a ship runs git see the
// commits as they are, not what a replace ref puts in their place.
func TestShipGitIgnoresReplaceRefs(t *testing.T) {
	r := newRig(t)
	git := r.Git // with the fixture's identity: CI has none to fall back on
	head := strings.TrimSpace(must(t, git, "rev-parse", "HEAD"))
	must(t, git, "replace", head, strings.TrimSpace(must(t, git, "commit-tree", head+"^{tree}", "-m", "stand-in")))
	for _, operator := range []bool{false, true} {
		out, err := Git{Dir: git.Dir, Env: git.Env, Operator: operator}.Run(context.Background(), "log", "-1", "--format=%s", head)
		if err != nil || strings.TrimSpace(out) == "" || strings.Contains(out, "stand-in") {
			t.Errorf("operator %v: subject %q, err %v", operator, out, err)
		}
	}
}
