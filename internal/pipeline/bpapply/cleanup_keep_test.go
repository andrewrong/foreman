package bpapply

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// test:dropped-bundle-branch-kept (D-593 6): a dropped bundle's requirement
// branch is kept (BranchKeeper.KeepBranch) before its session repository is
// removed; when keeping fails the repository stays and the next pass tries
// again; a plain requirement keeps nothing.
func TestDroppedBundleBranchKept(t *testing.T) {
	t.Parallel()
	e := newBPEnv(t)
	for _, id := range []string{"R-p-1", "R-p-2"} {
		e.req(id, "")
		e.exec(`UPDATE requirements SET session_repo = ?, session_repo_state = 'active', dropped_reason = 'test' WHERE id = ?`, "/s/"+id, id)
	}
	m := blueprint.New()
	m.State, m.PartsTotal, m.PartIdx, m.Branch = blueprint.Dropped, 3, 1, "foreman/R-p-1"
	e.seed("R-p-1", m)

	c := &keepCleaner{failKeep: 1}
	clean := func() bool {
		return CleanDropped(context.Background(), e.stores.Work, func(string) Cleaner { return c }, func(f string, a ...any) { t.Logf(f, a...) })
	}
	repoState := func(id string) (s string) {
		e.scan(`SELECT session_repo_state FROM requirements WHERE id = '`+id+`'`, &s)
		return s
	}
	clean()
	got := strings.Join(c.calls, " ")
	if !strings.Contains(got, "keep:R-p-1:foreman/R-p-1@/s/R-p-1") {
		t.Fatalf("a dropped bundle's branch is not kept: %s", got)
	}
	if strings.Contains(got, "repo:/s/R-p-1") || repoState("R-p-1") != "active" {
		t.Errorf("session repo removed (state %s) although keeping failed: %s", repoState("R-p-1"), got)
	}
	if strings.Contains(got, "keep:R-p-2") || !strings.Contains(got, "repo:/s/R-p-2") {
		t.Errorf("a plain requirement keeps nothing and is cleaned as before: %s", got)
	}
	clean()
	got = strings.Join(c.calls, " ")
	if i, j := strings.LastIndex(got, "keep:R-p-1"), strings.Index(got, "repo:/s/R-p-1"); j < 0 || i > j {
		t.Errorf("the repo goes only after the branch was kept: %s", got)
	}
	if repoState("R-p-1") != "released" {
		t.Errorf("session_repo_state = %s after a kept branch and a removal, want released", repoState("R-p-1"))
	}
}
