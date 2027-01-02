package ship

import (
	"context"
	"slices"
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
