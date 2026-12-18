package ship

import "context"

// The pre-flight check (D-519) is a dry-run that does not stop at the first
// failed gate: it runs the red check, merge, fast and slow gates through the
// same code a real ship uses and prints one PASS or FAIL for each.

// verdict prints the outcome of one gate in a check and remembers a failure.
func (s *Ship) verdict(gate string, ok bool) {
	if !s.Check {
		return
	}
	word := "PASS"
	if !ok {
		word, s.failed = "FAIL", true
	}
	s.say("gate %s: %s", gate, word)
}

// checkSlow runs the slow gate of a check and returns the exit code of the whole
// run: ExitGate when any gate failed, here or before.
func (s *Ship) checkSlow(ctx context.Context, in GateInput) int {
	err := s.Gates.Slow(ctx, in)
	if err != nil {
		s.say("slow gate failed: %v", err)
	}
	s.verdict("slow", err == nil)
	if c, ok := interrupted(ctx, false); ok {
		return c
	}
	if s.failed {
		return ExitGate
	}
	return ExitOK
}

// checkEnd prints the closing line of a check.
func (s *Ship) checkEnd(code int) {
	if !s.Check {
		return
	}
	if code == ExitOK {
		s.say("check OK")
		return
	}
	s.say("check FAILED (exit %d)", code)
}
