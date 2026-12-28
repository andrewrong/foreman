package merge

import (
	"context"
	"path/filepath"
	"slices"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// test:merged-requirement-leaves-no-branches (D-670): once a requirement is
// done the reconciler removes its branches and refs from the integration
// directory and deletes a remote branch the merge step left behind (the fake
// GitHub accepts the delete without removing the branch).
func TestMergedRequirementLeavesNoBranches(t *testing.T) {
	t.Parallel()
	s := NewScenario(t)
	s.Q.Push("coder", CoderCommits("implement Sum", OkFiles()))
	s.Finish()
	ctx := context.Background()
	for range 3 {
		s.Clk.Advance(5 * time.Second)
		if _, err := s.App.Sched.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		s.App.Sched.WaitSessions()
	}
	integ := filepath.Join(s.Cfg.Home, "projects", s.Cfg.Project, "integrate")
	left, err := s.F.Git.Run(ctx, integ, "for-each-ref", "--format=%(refname)", "refs/heads/foreman", "refs/foreman", "refs/remotes/origin/foreman")
	if err != nil || left != "" {
		t.Errorf("refs of the done requirement left in the integration directory: %q %v", left, err)
	}
	s.Gh.Set(func() {
		want := []string{"foreman/" + ReqID, "foreman/" + ReqID} // the merge step, then the reconciler
		if s.Bp() != "done" || !slices.Equal(s.Gh.DeletedBranches, want) {
			t.Errorf("state %s, remote branch deletes %v, want %v", s.Bp(), s.Gh.DeletedBranches, want)
		}
	})
}
