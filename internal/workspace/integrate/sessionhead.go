package integrate

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

// HeadError says the session's HEAD carries commits its requirement branch
// lacks (D-668), so what foreman reads from the branch is stale. Error is the
// feedback the coder gets.
type HeadError struct {
	Branch string
	On     string // the branch HEAD is on; empty when detached
	Head   string
	Tip    string // empty when the branch does not exist
}

func (e *HeadError) Error() string {
	where, tip := "detached", e.Tip
	if e.On != "" {
		where = "on branch " + e.On
	}
	if tip == "" {
		tip = "does not exist"
	}
	return fmt.Sprintf("The session HEAD is not on the requirement branch, so foreman did not take the code.\n"+
		"HEAD: %[1]s (%[2]s)\n%[3]s: %[4]s\n"+
		"foreman reads only %[3]s and never moves it, since history may have been rewritten. "+
		"Make sure HEAD is the final result (if the branch holds commits you still need, cherry-pick them onto HEAD), then run:\n"+
		"  git branch -f %[3]s HEAD && git switch %[3]s",
		e.Head, where, e.Branch, tip)
}

// sessionHead refuses a session repo whose HEAD has commits branch lacks. A
// HEAD detached at or behind the branch loses nothing and passes. It only reads
// the session repo, through ls-remote and fetch.
func (d *Dir) sessionHead(ctx context.Context, sessionRepo, branch, localRef string) error {
	headRef := StepRefPrefix + "head/" + strings.TrimPrefix(localRef, StepRefPrefix)
	if _, err := d.r.Run(ctx, d.Path, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags",
		"--no-recurse-submodules", "--", sessionRepo, "+HEAD:"+headRef); err != nil {
		return err
	}
	head, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--end-of-options", headRef+"^{commit}")
	if err != nil {
		return err
	}
	// "ref: refs/heads/<name>\tHEAD" comes first when HEAD is on a branch.
	refs, err := d.r.Run(ctx, d.Path, "ls-remote", "--symref", "--", sessionRepo, "HEAD", "refs/heads/"+branch)
	if err != nil {
		return err
	}
	he := &HeadError{Branch: branch, Head: head}
	for _, line := range strings.Split(refs, "\n") {
		value, name, _ := strings.Cut(line, "\t")
		switch {
		case strings.HasPrefix(value, "ref: "):
			he.On = strings.TrimPrefix(value, "ref: refs/heads/")
		case name == "refs/heads/"+branch:
			he.Tip = value
		}
	}
	if he.Tip == "" {
		return he
	}
	if _, err := d.r.Run(ctx, d.Path, "-c", "fetch.fsckObjects=true", "fetch", "--no-tags",
		"--no-recurse-submodules", "--", sessionRepo, "+refs/heads/"+branch+":"+localRef); err != nil {
		return err
	}
	if ok, err := d.Contains(ctx, he.Tip, head); err != nil || !ok {
		if err != nil {
			return err
		}
		return he
	}
	return nil
}

// LocalHeadError is the same question asked inside a session repo, by the L0
// script the coder runs: query is git in that repo, "" when it fails. The
// requirement branch is named by the repo's directory
// (projects/<p>/sessions/<req id>); elsewhere there is nothing to ask. A HEAD
// detached at or behind the branch passes with a note: nothing is lost yet, the
// next commit would be.
func LocalHeadError(repo string, query func(args ...string) string) (he *HeadError, note string) {
	if filepath.Base(filepath.Dir(repo)) != "sessions" {
		return nil, ""
	}
	branch, err := git.RequirementBranch(filepath.Base(repo))
	head := query("rev-parse", "--verify", "-q", "HEAD")
	on := query("symbolic-ref", "--short", "-q", "HEAD")
	if err != nil || head == "" || on == branch {
		return nil, ""
	}
	tip := query("rev-parse", "--verify", "-q", "refs/heads/"+branch)
	if tip != "" && query("merge-base", tip, head) == head {
		if on == "" {
			note = "note: HEAD is detached; run `git switch " + branch + "` before you commit again"
		}
		return nil, note
	}
	return &HeadError{Branch: branch, On: on, Head: head, Tip: tip}, ""
}
