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

// merged is a part already on the requirement branch: the squash commit and the
// session head it was made from (its Step-Head trailer).
type merged struct{ commit, head string }

// mergedParts lists the parts on reqRef, newest first. The default branch's
// history is excluded: the requirement branch has it as a second parent
// (withDefaultParent, sync merges), and a commit there that carries a
// Step-Head line is not a step of this requirement (D-197).
func (d *Dir) mergedParts(ctx context.Context, reqRef string) ([]merged, error) {
	args := []string{"log", "--topo-order", "--format=%H%n%B%x00", "-E", "--grep=^Step-Head: [0-9a-f]{40}$", reqRef}
	if _, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", "--quiet", d.mirrorBase()); err == nil {
		args = append(args, "^"+d.mirrorBase())
	}
	out, err := d.r.Run(ctx, d.Path, args...)
	if err != nil {
		return nil, err
	}
	var parts []merged
	for _, rec := range strings.Split(out, "\x00") {
		sha, body, _ := strings.Cut(strings.TrimSpace(rec), "\n")
		if m := stepHeadRE.FindStringSubmatch(body); m != nil {
			parts = append(parts, merged{sha, m[1]})
		}
	}
	return parts, nil
}

// isAncestor reports whether a is b or an ancestor of it; false also when a is
// no longer in the repository.
func (d *Dir) isAncestor(ctx context.Context, a, b string) bool {
	_, err := d.r.Run(ctx, d.Path, "merge-base", "--is-ancestor", a, b)
	return err == nil
}

// stepBase is where the step's own commits start: the newest session head an
// earlier step recorded that stepRef contains, else the merge base with the
// requirement branch.
func (d *Dir) stepBase(ctx context.Context, reqRef, stepRef string) (string, error) {
	mb, err := d.r.Line(ctx, d.Path, "merge-base", reqRef, stepRef)
	if err != nil {
		return "", fmt.Errorf("integrate: no merge base between %s and %s: %w", reqRef, stepRef, err)
	}
	parts, err := d.mergedParts(ctx, reqRef)
	if err != nil {
		return "", err
	}
	for _, p := range parts {
		if d.isAncestor(ctx, p.head, stepRef) {
			return p.head, nil
		}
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

// ConflictError reports the files a merge conflicted in, or, when the histories
// do not say what to merge from (D-675), the files the two sides differ in.
// Nothing has been moved.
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

// SquashMergeBack merges the requirement branch and the step's head with git
// merge-tree and commits the resulting tree on the branch tip as one commit
// (state-machine S42 note, D-675); nothing is checked out. It is idempotent on
// the Step-Id and Step-Head trailers together: the same step at the same
// session head is a no-op, a newer head of the same step (a repair round after
// the review) is merged as a further commit (D-293). The merge base is git's
// own except when the session kept its commits after a part was squashed onto
// the branch (see recordedBase).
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
	rec, err := d.recordedBase(ctx, tip, stepHead)
	if err != nil {
		return MergeResult{}, err
	}
	// from is where the step's own commits start (for the PR-Body trailers),
	// base what its tree is compared against.
	from, base := tip, rec
	if rec != "" {
		from = rec
	} else if base, err = d.r.Line(ctx, d.Path, "merge-base", tip, stepHead); err != nil {
		return MergeResult{}, fmt.Errorf("integrate: no merge base between %s and %s: %w", reqRef, s.StepRef, err)
	}
	stepTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", s.StepRef+"^{tree}")
	if err != nil {
		return MergeResult{}, err
	}
	baseTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", base+"^{tree}")
	if err != nil {
		return MergeResult{}, err
	}
	if stepTree == baseTree {
		return d.trailerOnlyMerge(ctx, s, branch, tip, base, stepHead)
	}
	tree, err := d.mergeTree(ctx, rec, tip, stepHead)
	if err != nil {
		return MergeResult{}, err
	}
	tipTree, err := d.r.Line(ctx, d.Path, "rev-parse", "--verify", tip+"^{tree}")
	if err != nil {
		return MergeResult{}, err
	}
	if tree == tipTree {
		return MergeResult{SHA: tip, Empty: true}, nil
	}
	// The squash drops the coder's commit messages; the PR-Body trailers (D-137)
	// are carried over so that PRBodyLines can read them from the branch.
	carried, err := d.trailerLines(ctx, from+".."+stepHead, PRBodyKey)
	if err != nil {
		return MergeResult{}, err
	}
	squash, err := d.r.Line(ctx, d.Path, "commit-tree", tree, "-p", tip, "-m", stepMessage(s, stepHead, carried))
	if err != nil {
		return MergeResult{}, err
	}
	// A step whose head contains the default branch (the coder merged it to
	// resolve a conflict, D-197) must leave the requirement branch containing
	// it too: the squash has dropped the merge, and without the default tip as
	// a parent the push-time sync would merge the same change again and meet
	// the same conflict.
	final, err := d.withDefaultParent(ctx, s.StepID, stepHead, squash)
	if err != nil {
		return MergeResult{}, err
	}
	return d.advance(ctx, reqRef, tip, final)
}

func stepMessage(s MergeSpec, stepHead string, carried []string) string {
	msg := s.Subject + "\n\nStep-Head: " + stepHead + "\nStep-Id: " + s.StepID
	for _, l := range carried {
		msg += "\n" + PRBodyKey + ": " + l
	}
	return msg
}

// advance moves the requirement branch from tip to commit, which descends from it.
func (d *Dir) advance(ctx context.Context, reqRef, tip, commit string) (MergeResult, error) {
	if _, err := d.r.Run(ctx, d.Path, "update-ref", reqRef, commit, tip); err != nil {
		return MergeResult{}, err
	}
	return MergeResult{SHA: commit}, nil
}

// recordedBase is the merge base to force on the merge of tip and stepHead, ""
// for git's own (D-675).
//
// git's own is right when stepHead contains the newest squash on the branch, as
// a session re-cloned after a merge-back does, or has nothing to do with any
// recorded part. A session that kept its own commits shares no history with the
// squash, so git would pick an older base and keep what the session has removed
// since: the merge then starts at the newest recorded Step-Head. When the
// histories do not say what to start from, it is a *ConflictError instead of a
// guess: a head carrying a rewritten copy of a merged part, only an older
// record left, or content shared by both sides that the record lacks.
func (d *Dir) recordedBase(ctx context.Context, tip, stepHead string) (string, error) {
	parts, err := d.mergedParts(ctx, tip)
	if err != nil || len(parts) == 0 || d.isAncestor(ctx, parts[0].commit, stepHead) {
		return "", err
	}
	own, err := d.mergedParts(ctx, tip+".."+stepHead)
	if err != nil {
		return "", err
	}
	for _, c := range own {
		if slices.ContainsFunc(parts, func(p merged) bool { return p.head == c.head }) {
			return "", d.ambiguous(ctx, tip, stepHead)
		}
	}
	i := slices.IndexFunc(parts, func(p merged) bool { return d.isAncestor(ctx, p.head, stepHead) })
	switch {
	case i < 0:
		return "", nil
	case parts[i].head != parts[0].head:
		return "", d.ambiguous(ctx, tip, stepHead)
	}
	rec := parts[i].head
	if d.isAncestor(ctx, rec, tip) {
		return "", nil
	}
	bases, err := d.r.Run(ctx, d.Path, "merge-base", "--all", tip, stepHead)
	if err != nil {
		return "", err
	}
	for _, b := range strings.Fields(bases) {
		if !d.isAncestor(ctx, b, rec) {
			return "", d.ambiguous(ctx, tip, stepHead)
		}
	}
	return rec, nil
}

// ambiguous is the conflict for histories that do not say what to merge from.
func (d *Dir) ambiguous(ctx context.Context, tip, stepHead string) error {
	out, err := d.r.Run(ctx, d.Path, "diff", "--name-only", "--no-renames", tip, stepHead)
	if err != nil {
		return err
	}
	return &ConflictError{Files: strings.Fields(out)}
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
	commit, err := d.r.Line(ctx, d.Path, "commit-tree", tip+"^{tree}", "-p", tip, "-m", stepMessage(s, stepHead, carried))
	if err != nil {
		return MergeResult{}, err
	}
	return d.advance(ctx, "refs/heads/"+branch, tip, commit)
}
