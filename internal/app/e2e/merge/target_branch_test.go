package merge

import (
	"context"
	"strings"
	"testing"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

const targetBranch = "release"

// remoteHas reports whether the remote's ref holds the file.
func remoteHas(t *testing.T, f *Fixture, ref, file string) bool {
	t.Helper()
	out, err := f.Git.Run(context.Background(), f.Remote, "ls-tree", "--name-only", ref, file)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(out) == file
}

// test:target-branch-starts-and-opens-pr-on-target (D-205): the project sets
// target_branch = release while the remote's HEAD is main and the two differ.
// The requirement branch starts from release, the PR is opened against
// release, and main is neither a parent of the branch nor touched.
func TestTargetBranchStartsAndOpensPrOnTarget(t *testing.T) {
	t.Parallel()
	s := NewScenarioTarget(t, targetBranch)
	f := s.F
	releaseTip, mainTip := f.RemoteSHA("refs/heads/release"), f.RemoteSHA("refs/heads/main")
	s.Finish()

	if len(s.Gh.Created) != 1 || s.Gh.Created[0].Base != targetBranch {
		t.Fatalf("created PRs %+v, want one with base %q", s.Gh.Created, targetBranch)
	}
	branch := "refs/heads/foreman/" + ReqID
	if mb, _ := f.Git.Line(context.Background(), f.Remote, "merge-base", branch, "refs/heads/release"); mb != releaseTip {
		t.Errorf("branch forks from %s, want the release tip %s", mb, releaseTip)
	}
	if !remoteHas(t, f, branch, "release.txt") || remoteHas(t, f, branch, "main-only.txt") {
		t.Error("the requirement branch did not start from release (release.txt missing or main-only.txt present)")
	}
	if got := f.RemoteSHA("refs/heads/main"); got != mainTip {
		t.Errorf("default branch moved: %s -> %s", mainTip, got)
	}
	if got := f.RemoteSHA("refs/heads/release"); got != releaseTip {
		t.Errorf("target branch moved by foremand: %s -> %s", releaseTip, got)
	}
}

// test:target-branch-conflict-parent-is-target (D-205, D-197): the target
// branch changed the line the PR changed. The fix coder's refs/foreman/default
// is the tip of release, not of main: merging it brings release.txt and the
// owner's edit, never main-only.txt.
func TestTargetBranchConflictParentIsTarget(t *testing.T) {
	t.Parallel()
	s, ids := conflictScenarioOn(t, NewScenarioTarget(t, targetBranch))
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		{Git: []string{"merge", "--no-edit", "-X", "theirs", "refs/foreman/default"}},
		{Write: &scripted.Write{Path: "README.txt", Content: readme("main edit and pr edit", "last")}},
		{Git: []string{"add", "-A"}},
		{Git: []string{"commit", "-q", "-m", "combine both edits"}},
		resultOK(ids, "merged"),
		{Finish: &scripted.Finish{Turns: 2, Input: 100, Output: 20, Text: "done"}},
	}})
	s.Finish()

	if len(s.Gh.Merges) != 1 {
		t.Fatalf("merges %+v, want one after the conflict was resolved", s.Gh.Merges)
	}
	branch := "refs/heads/foreman/" + ReqID
	if !remoteHas(t, s.F, branch, "release.txt") || remoteHas(t, s.F, branch, "main-only.txt") {
		t.Error("the conflict parent was not the target branch (release.txt missing or main-only.txt present)")
	}
	if len(s.Gh.Created) == 0 || s.Gh.Created[0].Base != targetBranch {
		t.Errorf("created PRs %+v, want base %q", s.Gh.Created, targetBranch)
	}
}
