package blueprint

import "time"

// Bound states the deadline or bounded-wait note of each non-terminal state
// (inv5, C-02); BoundOf gives the concrete wait where there is one.
func Bound(state string) string {
	switch state {
	case Queued:
		return "1h starvation alert, exit is dispatch"
	case Waiting:
		return "deps: prerequisites reach a terminal state; quota: resets_at+5m or 30m; infra: backoff; access: 10m; base_red and ci_quota: 15m, then back to ci_wait"
	case Coding:
		return "session max_turns and silence detection"
	case Checking:
		return "check deadline; timeout is infra"
	case Reviewing:
		return "reviewer turn cap; timeout is infra"
	case CIWait:
		return "35m, then ci_progress (CI running), deadline_passed (CI never started: one more 35m, then hand off) or the verdict"
	case Merging:
		return "merge slot deadline; ci_progress extends up to merge_waits"
	case HoldTurns, HoldCost, HoldReview, HoldEnv, HoldGuardrail, HoldPrivacy, HandedOff:
		return "one owner reminder after 4h, then stays until the owner answers"
	}
	return ""
}

// BoundOf is the wait bound that starts when a requirement enters m.State
// (0 when the state is bounded by other events, see Bound).
func BoundOf(m Machine, resetsIn time.Duration) time.Duration {
	switch m.State {
	case Queued:
		return time.Hour
	case Waiting:
		switch m.Reason {
		case "infra":
			return Backoff(m.Counters["infra"])
		case "access":
			return 10 * time.Minute
		case "base_red", "ci_quota": // D-449, D-684
			return 15 * time.Minute
		case "quota":
			if resetsIn > 0 {
				return resetsIn + 5*time.Minute
			}
			return 30 * time.Minute
		}
	case CIWait:
		return 35 * time.Minute
	case HoldTurns, HoldCost, HoldReview, HoldEnv, HoldGuardrail, HoldPrivacy, HandedOff:
		return 4 * time.Hour
	}
	return 0
}
