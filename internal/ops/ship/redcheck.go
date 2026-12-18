package ship

import (
	"context"
	"slices"
	"strings"
)

// redPhase runs the test-first check of every branch before anything is merged.
// A branch that fails is dropped and the rest still ship; when none is left the
// run ends. It runs for a dry-run too, so both make the same decisions.
func (s *Ship) redPhase(ctx context.Context, rec *Record, in *GateInput) int {
	var kept []Branch
	for _, b := range in.Branches {
		if slices.Contains(s.NoRedCheck, b.Name) {
			s.say("red check skipped for %s (--no-red-check)", b.Name)
			kept = append(kept, b)
			continue
		}
		if err := s.Gates.Red(ctx, b); err != nil {
			if c, ok := interrupted(ctx, false); ok {
				return c
			}
			rec.Dropped = append(rec.Dropped, b.Name)
			continue
		}
		kept = append(kept, b)
	}
	for _, b := range rec.Dropped {
		s.say("dropped %s: red check failed; if the change cannot go red (copy/test-only), rerun with --no-red-check %s", b, b)
	}
	s.verdict("red", len(rec.Dropped) == 0)
	if len(kept) == 0 {
		s.say("no branch left after red check")
		return ExitGate
	}
	in.Branches = kept
	s.Branches = nil
	for _, b := range kept {
		s.Branches = append(s.Branches, b.Name)
	}
	return ExitOK
}

// revertMissing stands for a file absent from a revision.
const revertMissing = "MISSING"

// revertPhase refuses a branch that puts a file back to how it was before one of
// the last 15 first-parent commits of BASE (after the 319 squash silently undid
// 318 and 320). SHIP_ALLOW_REVERT turns the refusal into a warning.
func (s *Ship) revertPhase(ctx context.Context, in GateInput) int {
	for _, b := range in.Branches {
		if !s.reverts(ctx, in.Base, b) {
			continue
		}
		if s.AllowRevert {
			s.say("SHIP_ALLOW_REVERT=1: continuing despite reverts in %s", b.Name)
			continue
		}
		s.say("revert gate failed for %s", b.Name)
		return ExitGate
	}
	return ExitOK
}

func (s *Ship) blob(ctx context.Context, rev, file string) string {
	out, err := s.Git.Run(ctx, "rev-parse", "-q", "--verify", rev+":"+file)
	if err != nil {
		return revertMissing
	}
	return strings.TrimSpace(out)
}

// reverts reports (and prints) every file b sets back to its content before a
// recent commit M of base: the blob equals the one at M^1, differs from the one
// at M and from the one at the merge base.
func (s *Ship) reverts(ctx context.Context, base string, b Branch) bool {
	ms, _ := s.Git.Run(ctx, "rev-list", "--first-parent", "--max-count=15", base)
	changed, _ := s.Git.Run(ctx, "diff", "--name-only", b.MergeBase, b.Name)
	found := false
	for _, f := range lines(changed) {
		bb := s.blob(ctx, b.Name, f)
		if bb == s.blob(ctx, b.MergeBase, f) {
			continue
		}
		for _, m := range lines(ms) {
			if _, err := s.Git.Run(ctx, "rev-parse", "-q", "--verify", m+"^1"); err != nil {
				continue
			}
			pb, mm := s.blob(ctx, m+"^1", f), s.blob(ctx, m, f)
			if pb == mm || bb != pb {
				continue
			}
			subj, _ := s.Git.Run(ctx, "log", "-1", "--format=%h %s", m)
			s.say("branch %s reverts %s on %s; rebase onto %s or justify (SHIP_ALLOW_REVERT=1 to override)", b.Name, strings.TrimSpace(subj), f, s.Dev)
			found = true
			break
		}
	}
	return found
}
