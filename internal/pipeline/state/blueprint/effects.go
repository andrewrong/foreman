package blueprint

import "strings"

// Who carries out an effect of a table row (D-244). Every effect a row names
// must be one of these; Decide refuses an effect nobody owns, so a new effect
// string cannot be added to the table and silently do nothing.
const (
	// EffectMachine: Decide changes the machine itself (counters, hold, turns).
	EffectMachine = "machine"
	// EffectData: internal/pipeline/lifecycle writes rows in the transaction
	// (asks, notify_queue, findings).
	EffectData = "data"
	// EffectExecutor: bpexec and the scheduler do it from the state the machine
	// entered (runs, the branch, the session repo, the check, the deadline) or
	// the inbox does it before the machine exists (draft rejection).
	EffectExecutor = "executor"
)

// EffectKind returns who carries out effect e, or "" when nobody does.
func EffectKind(e string) string {
	for _, p := range []string{"inc:", "reset:", "set:", "req_hold:owner:", "resume:"} { // resume:<stage> is added by Decide when a wait or hold ends
		if strings.HasPrefix(e, p) {
			return EffectMachine
		}
	}
	if strings.HasPrefix(e, "create_run:") {
		return EffectExecutor
	}
	switch e {
	case "release_hold", "record_resume_stage", "add_turn_ceiling", "add_turns", "advance_part", "start_over", "set_budget", "drop_requirement", "record_waiver_if_any", "auto_raise_cost":
		return EffectMachine
	case "create_owner_ask", "alert_starved", "remind_owner", "notify_handoff", "add_findings", "add_findings:check", "inject_denial", "swap_part_spec", "close_findings", "notify_ci_quota", "force_ci_rerun":
		return EffectData
	case "create_requirement(flow=blueprint)", "create_branch", "start_check", "kill_run", "release_session_repo", "extend_deadline", "notify_reject_once":
		return EffectExecutor
	}
	return ""
}
