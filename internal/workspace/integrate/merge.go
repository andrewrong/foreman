package integrate

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

var stepHeadRE = regexp.MustCompile(`(?m)^Step-Head: ([0-9a-f]{40})$`)

// lastMergedHead returns the newest session head recorded on the requirement
// branch (Step-Head trailer) that is an ancestor of stepRef, "" if none. The
// default branch's history is excluded: the requirement branch has it as a
// second parent (withDefaultParent, sync merges), and a commit there that
// carries a Step-Head line is not a step of this requirement (D-197).
func (d *Dir) lastMergedHead(ctx context.Context, reqRef, stepRef string) (string, error) {
	args := []string{"log", "--format=%B%x00", "-E", "--grep=^Step-Head: [0-9a-f]{40}$", reqRef}
	if _, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--quiet", d.mirrorBase()); err == nil {
		args = append(args, "^"+d.mirrorBase())
	}
	out, err := d.r.Run(ctx, d.Path, args...)
	if err != nil {
		return "", err
	}
	for _, m := range stepHeadRE.FindAllStringSubmatch(out, -1) {
		if _, err := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", m[1], stepRef); err == nil {
			return m[1], nil
		}
	}
	return "", nil
}

// stepBase is where the squash of stepRef starts: the newest session head an
// earlier step recorded, else the merge base with the requirement branch.
func (d *Dir) stepBase(ctx context.Context, reqRef, stepRef string) (string, error) {
	mb, err := d.r.Line(ctx, d.Path, "merge-base", reqRef, stepRef)
	if err != nil {
		return "", fmt.Errorf("integrate: no merge base between %s and %s: %w", reqRef, stepRef, err)
	}
	if prev, err := d.lastMergedHead(ctx, reqRef, stepRef); err != nil {
		return "", err
	} else if prev != "" {
		mb = prev
	}
	return mb, nil
}

// StepBase is the commit the step at stepRef (a ref under refs/foreman/, from
// FetchFromSession) starts from; stepRef's commits since StepBase are what
// the step changes. reqID names the requirement branch.
func (d *Dir) StepBase(ctx context.Context, reqID, stepRef string) (string, error) {
	branch, err := git.RequirementBranch(reqID)
	if err != nil {
		return "", err
	}
	if err := git.ValidateName(stepRef); err != nil || !strings.HasPrefix(stepRef, StepRefPrefix) {
		return "", git.ErrInvalidName
	}
	// The branch is not created here: the check stage calls this long before
	// the merge-back, and the branch must start from the default branch as it
	// is then.
	reqRef := "refs/heads/" + branch
	if _, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--quiet", reqRef); err != nil {
		reqRef = d.startRef(ctx, branch)
	}
	return d.stepBase(ctx, reqRef, stepRef)
}

// ErrMergeConflict is wrapped by *ConflictError.
var ErrMergeConflict = errors.New("integrate: merge-back conflict")

// ConflictError reports the files that conflicted while rebasing the squashed
// step onto the requirement branch. The rebase is aborted before returning.
type ConflictError struct{ Files []string }

func (e *ConflictError) Error() string {
	return fmt.Sprintf("%v: %s", ErrMergeConflict, strings.Join(e.Files, ", "))
}
func (e *ConflictError) Unwrap() error { return ErrMergeConflict }

// MergeSpec describes one step to merge back.
type MergeSpec struct {
	ReqID   string
	StepID  string
	StepRef string // local ref from FetchFromSession (under refs/foreman/)
	Subject string // commit subject; a Step-Id trailer is appended
}

// MergeResult is the outcome of SquashMergeBack.
type MergeResult struct {
	SHA           string // requirement branch tip after the call
	AlreadyMerged bool   // a commit with this Step-Id and this session head already existed
	Empty         bool   // the step introduced nothing; branch unchanged
}

// SquashMergeBack squashes the step's commits into one commit, rebases it onto
// the requirement branch and fast-forwards the branch (state-machine S42
// note). It is idempotent on the Step-Id and Step-Head trailers together: the
// same step at the same session head is a no-op, a newer head of the same
// step (a repair round after the review) is merged as a further commit (D-293).
//
// The squash starts where the session branch was when an earlier step of the
// requirement was merged back: that step's session head is recorded in a
// Step-Head trailer, and the newest recorded head that is an ancestor of this
// step's head is the parent of the squash. Without it the session branch's
// whole history since the merge base would be squashed again and collide with
// the already merged earlier steps (add/add on every file they created).
// With no earlier step the parent is the merge-base with the requirement
// branch.
func (d *Dir) SquashMergeBack(ctx context.Context, s MergeSpec) (MergeResult, error) {
	branch, err := git.RequirementBranch(s.ReqID)
	if err != nil {
		return MergeResult{}, err
	}
	if err := git.ValidateStepID(s.StepID); err != nil {
		return MergeResult{}, err
	}
	if err := git.ValidateName(s.StepRef); err != nil || !strings.HasPrefix(s.StepRef, StepRefPrefix) {
		return MergeResult{}, git.ErrInvalidName
	}
	if strings.TrimSpace(s.Subject) == "" || strings.HasPrefix(s.Subject, "-") {
		return MergeResult{}, errors.New("integrate: empty or option-like subject")
	}
	if err := d.ensureBranch(ctx, branch); err != nil {
		return MergeResult{}, err
	}
	reqRef := "refs/heads/" + branch
	tip, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", reqRef)
	if err != nil {
		return MergeResult{}, err
	}
	stepHead, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", s.StepRef+"^{commit}")
	if err != nil {
		return MergeResult{}, err
	}
	// Already merged means this step at this session head: a Step-Id alone is
	// not enough, a repair round after the review (same step id, newer head)
	// must still reach the branch (D-293).
	idPat := "^Step-Id: " + regexp.QuoteMeta(s.StepID) + "$"
	if prev, err := d.r.Line(ctx, d.Path, "log", "-n1", "--format=%H", "-E", "--all-match",
		"--grep="+idPat, "--grep=^Step-Head: "+stepHead+"$", reqRef); err != nil {
		return MergeResult{}, err
	} else if prev != "" {
		return MergeResult{SHA: tip, AlreadyMerged: true}, nil
	}
	mb, err := d.stepBase(ctx, reqRef, s.StepRef)
	if err != nil {
		return MergeResult{}, err
	}
	stepTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", s.StepRef+"^{tree}")
	if err != nil {
		return MergeResult{}, err
	}
	mbTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", mb+"^{tree}")
	if err != nil {
		return MergeResult{}, err
	}
	if stepTree == mbTree {
		return d.trailerOnlyMerge(ctx, s, branch, tip, mb, stepHead)
	}
	// The default branch merged into the requirement branch and into the session
	// branch by two different commits leaves two merge bases. A squash has one
	// parent, and either base alone conflicts on what the other one brought in,
	// so git merges the two heads itself (D-672). A recorded Step-Head is never
	// among them: the squash left it out of the requirement branch.
	bases, err := d.r.Run(ctx, d.Path, "merge-base", "--all", tip, stepHead)
	if err != nil {
		return MergeResult{}, err
	}
	from, apply := mb, d.squashRebase
	if all := strings.Fields(bases); len(all) > 1 && slices.Contains(all, mb) {
		from, apply = tip, d.squashMergeTree
	}
	// The squash drops the coder's commit messages; the PR-Body trailers (D-137)
	// are carried over so that PRBodyLines can read them from the branch.
	carried, err := d.trailerLines(ctx, from+".."+stepHead, PRBodyKey)
	if err != nil {
		return MergeResult{}, err
	}
	msg := s.Subject + "\n\nStep-Head: " + stepHead + "\nStep-Id: " + s.StepID
	for _, l := range carried {
		msg += "\n" + PRBodyKey + ": " + l
	}
	rebased, err := apply(ctx, mb, tip, stepTree, stepHead, msg)
	if err != nil {
		return MergeResult{}, err
	}
	if _, err := d.r.Run(ctx, d.Path, "checkout", "--quiet", "--force", branch); err != nil {
		return MergeResult{}, err
	}
	if rebased == tip {
		return MergeResult{SHA: tip, Empty: true}, nil
	}
	// A step whose head contains the default branch (the coder merged it to
	// resolve a conflict, D-197) must leave the requirement branch containing
	// it too: the squash has dropped the merge, and without the default tip as
	// a parent the push-time sync would merge the same change again and meet
	// the same conflict.
	final, err := d.withDefaultParent(ctx, s.StepID, stepHead, rebased)
	if err != nil {
		return MergeResult{}, err
	}
	if _, err := d.r.Run(ctx, d.Path, "merge", "--quiet", "--ff-only", final); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{SHA: final}, nil
}

// squashRebase commits stepTree on mb and rebases that one commit onto tip.
func (d *Dir) squashRebase(ctx context.Context, mb, tip, stepTree, _, msg string) (string, error) {
	squash, err := d.r.Line(ctx, d.Path, "commit-tree", stepTree, "-p", mb, "-m", msg)
	if err != nil {
		return "", err
	}
	if _, err := d.r.Run(ctx, d.Path, "checkout", "--quiet", "--force", "--detach", squash); err != nil {
		return "", err
	}
	if _, err := d.r.Run(ctx, d.Path, "rebase", "--quiet", tip); err != nil {
		files, _ := d.r.Run(ctx, d.Path, "diff", "--name-only", "--diff-filter=U")
		_, _ = d.r.Run(ctx, d.Path, "rebase", "--abort")
		if _, ok := err.(*git.Error); !ok {
			return "", err
		}
		return "", &ConflictError{Files: strings.Fields(files)}
	}
	return d.r.Line(ctx, d.Path, "rev-parse", "--verify", "HEAD")
}

// squashMergeTree commits the merge of tip and stepHead on tip, or returns tip
// when the merge changes nothing.
func (d *Dir) squashMergeTree(ctx context.Context, _, tip, _, stepHead, msg string) (string, error) {
	tree, err := d.mergeTree(ctx, tip, stepHead)
	if err != nil {
		return "", err
	}
	tipTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil || tree == tipTree {
		return tip, err
	}
	return d.r.Line(ctx, d.Path, "commit-tree", tree, "-p", tip, "-m", msg)
}

// withDefaultParent returns rebased, or a merge commit with the same tree and
// the default branch tip as second parent when stepHead contains the default
// branch and rebased does not.
func (d *Dir) withDefaultParent(ctx context.Context, stepID, stepHead, rebased string) (string, error) {
	stepBehind, err := d.BehindBase(ctx, stepHead)
	if err != nil || stepBehind {
		return rebased, err
	}
	behind, err := d.BehindBase(ctx, rebased)
	if err != nil || !behind {
		return rebased, err
	}
	return d.r.Line(ctx, d.Path, "commit-tree", rebased+"^{tree}", "-p", rebased, "-p", d.mirrorBase(),
		"-m", "Merge the default branch\n\nStep-Id: "+stepID+"-sync")
}

// trailerOnlyMerge handles a step that changes no file. Its PR-Body trailers
// (D-137) would be lost with the squash, so a step whose trailers say
// something the requirement branch does not already end with becomes an empty
// commit on the branch tip carrying them, and the PR body is corrected on the
// next poll (D-605). Otherwise the step is Empty and the branch is unchanged.
func (d *Dir) trailerOnlyMerge(ctx context.Context, s MergeSpec, branch, tip, mb, stepHead string) (MergeResult, error) {
	carried, err := d.trailerLines(ctx, mb+".."+stepHead, PRBodyKey)
	if err != nil {
		return MergeResult{}, err
	}
	if len(carried) == 0 {
		return MergeResult{SHA: tip, Empty: true}, nil
	}
	have, err := d.trailerLines(ctx, d.mirrorBase()+"..refs/heads/"+branch, PRBodyKey)
	if err != nil {
		return MergeResult{}, err
	}
	if len(have) >= len(carried) && slices.Equal(have[len(have)-len(carried):], carried) {
		return MergeResult{SHA: tip, Empty: true}, nil
	}
	msg := s.Subject + "\n\nStep-Head: " + stepHead + "\nStep-Id: " + s.StepID
	for _, l := range carried {
		msg += "\n" + PRBodyKey + ": " + l
	}
	commit, err := d.r.Line(ctx, d.Path, "commit-tree", tip+"^{tree}", "-p", tip, "-m", msg)
	if err != nil {
		return MergeResult{}, err
	}
	if _, err := d.r.Run(ctx, d.Path, "checkout", "--quiet", "--force", branch); err != nil {
		return MergeResult{}, err
	}
	if _, err := d.r.Run(ctx, d.Path, "merge", "--quiet", "--ff-only", commit); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{SHA: commit}, nil
}
