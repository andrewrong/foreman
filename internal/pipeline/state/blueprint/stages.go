package blueprint

// Stages is the pipeline after intake, in the order the work moves (D-246). A
// stage's ok edge goes to the next one in this list. To add a stage, add one
// definition here; the rows every stage shares are generated from it.
func Stages() []StageDef {
	return []StageDef{
		{
			Name: Coding, Role: "coder", Model: true, Queued: true, SessionKey: "coder", Mode: "initial",
			Ok: &OkEdge{Event: "coder_ok", Effects: []string{"record_waiver_if_any"}},
			Counted: []CountedEdge{
				{Event: "bad_result", To: Queued, Effects: []string{"inc:bad_result", "add_findings", "set:next_session=continue"}},
				{Event: "coder_env_blocked", To: HoldEnv, Effects: []string{"inc:env_blocks", "req_hold:owner:env", "record_resume_stage", "create_owner_ask"}},
				{Event: "infra", To: Waiting, Effects: []string{"inc:infra", "set:reason=infra", "set:resume_stage=queued", "set:next_session=continue"}},
				{Event: "silent", To: Queued, Effects: []string{"inc:silent", "set:next_session=continue"}},
				{Event: "access_request", To: Waiting, Effects: []string{"inc:access_requests", "set:reason=access", "create_owner_ask"}},
			},
		},
		{
			Name: Checking, Enter: []string{"start_check"},
			Ok:   &OkEdge{Event: "check_pass"},
			Fail: &FailEdge{Event: "check_fail", Findings: "add_findings:check", Mode: "repair"},
			Counted: []CountedEdge{
				{Event: "infra", To: Waiting, Effects: []string{"inc:infra", "set:reason=infra", "set:resume_stage=checking"}},
			},
		},
		{
			Name: Reviewing, Role: "reviewer", Model: true, Enter: []string{"create_run:reviewer"},
			Ok:   &OkEdge{Event: "review_approve", PerPart: true, Effects: []string{"set:last_reviewed_sha=head"}},
			Fail: &FailEdge{Event: "review_changes", Findings: "add_findings", Mode: "repair"},
			Counted: []CountedEdge{
				{Event: "infra", To: Waiting, Effects: []string{"inc:infra", "set:reason=infra", "set:resume_stage=checking"}},
			},
		},
		{Name: CIWait, Role: "ci_watch", Enter: []string{"create_run:ci_watch"}},
		{Name: Merging, Role: "merge", Enter: []string{"create_run:merge"}},
	}
}

// generatedRows is every row the stage list produces.
func generatedRows() []Row {
	ss := Stages()
	var out []Row
	for i := range ss {
		out = append(out, rows(ss, i)...)
	}
	return out
}

// exceptionRows are the rows that follow no stage pattern: intake, dispatch,
// waiting, the holds, the limits with their own guards, the later stages, and the
// owner's commands. They are listed, not generated, so a reader sees every
// special case in one place.
func exceptionRows() []Row {
	return []Row{
		r("B01", "drafted", "draft_valid", nil, Queued, "create_requirement(flow=blueprint)", "create_branch", "set:next_session=initial", "set:parts=total", "set_budget"),
		r("B02", "drafted", "draft_invalid", nil, Rejected, "notify_reject_once"),
		r("B03", "queued", "dispatch", G{"cost": "over"}, HoldCost, "req_hold:owner:cost", "record_resume_stage", "create_owner_ask"),
		r("B04", "queued", "dispatch", G{"cost": "ok", "deps": "pending"}, Waiting, "set:reason=deps", "set:resume_stage=queued"),
		r("B05", "queued", "dispatch", G{"cost": "ok", "deps": "done", "lease": "wait"}, Waiting, "set:reason=quota", "set:resume_stage=queued"),
		r("B06", "queued", "dispatch", G{"cost": "ok", "deps": "done", "lease": "ok"}, Coding, "create_run:coder(mode=next_session)"),
		r("B07", "queued", "deadline_passed", nil, Queued, "alert_starved", "extend_deadline"),
		r("B10", "waiting", "deps_done", G{"reason": "deps"}, "resume_stage"),
		r("B11", "waiting", "dep_dropped", G{"reason": "deps"}, HandedOff, "notify_handoff"),
		r("B12", "waiting", "lease_granted", G{"reason": "quota"}, "resume_stage"),
		r("B13", "waiting", "deadline_passed", G{"reason": "quota"}, "resume_stage"),
		r("B14", "waiting", "deadline_passed", G{"reason": "infra"}, "resume_stage"),
		r("B15", "waiting", "access_granted", G{"reason": "access"}, Queued, "set:next_session=continue"),
		r("B16", "waiting", "access_denied", G{"reason": "access"}, Queued, "inject_denial", "set:next_session=continue"),
		r("B116", "waiting", "deadline_passed", G{"reason": "base_red"}, "resume_stage"),
		r("B119", "waiting", "deadline_passed", G{"reason": "ci_quota"}, "resume_stage"),
		r("B120", "waiting", "owner_continue", G{"reason": "ci_quota"}, CIWait, "force_ci_rerun"),
		r("B17", "waiting", "deadline_passed", G{"reason": "access"}, HandedOff, "notify_handoff"),
		r("B25", "coding", "max_turns", G{"turns": "below_ceiling"}, Queued, "add_turns", "set:next_session=continue"),
		r("B26", "coding", "max_turns", G{"turns": "at_ceiling"}, HoldTurns, "add_turns", "req_hold:owner:turns", "record_resume_stage", "create_owner_ask"),
		// D-289: a coder that declares a foreman defect or a spec conflict cannot be helped by another
		// session, and "unexpected" is bpexec's answer to any event of a finished run the table has no row
		// for: both end the run and hand off, never leave the run open.
		// D-291: the coder-stage rows also keep the session's words as a check finding, the brief of the
		// coder that the owner's continue starts (B102).
		r("B33", "coding", "foreman_defect", nil, HandedOff, "add_findings:check", "notify_handoff"),
		r("B34", "coding", "spec_conflict", nil, HandedOff, "add_findings:check", "notify_handoff"),
		r("B35", "checking reviewing ci_wait merging", "unexpected", nil, HandedOff, "notify_handoff"),
		r("B36", "coding", "unexpected", nil, HandedOff, "add_findings:check", "notify_handoff"),
		// D-534: a reviewer that declares a foreman defect (R-optdesk-332: it could not render the design)
		// hands off as that defect, not as "unexpected". No finding: no coder session follows a reviewer
		// hand-off, so nothing would read it.
		r("B37", "reviewing", "foreman_defect", nil, HandedOff, "notify_handoff"),
		r("B54", "reviewing", "bad_result", G{"counter": "below", "cost": "ok"}, Reviewing, "inc:bad_result", "create_run:reviewer"),
		r("B58", "reviewing", "bad_result", G{"counter": "below", "cost": "over"}, HoldCost, "req_hold:owner:cost", "set:resume_stage=reviewing", "create_owner_ask"),
		r("B55", "reviewing", "bad_result", G{"counter": "at_cap"}, HoldReview, "req_hold:owner:review", "create_owner_ask"),
		r("B60", "ci_wait", "ci_pass", nil, Merging, "reset:ci_extensions", "reset:base_red_waits", "create_run:merge"),
		r("B61", "ci_wait merging", "ci_fail", G{"source": "own", "rounds": "below", "repeat": "new"}, Queued, "reset:ci_extensions", "inc:repair_rounds", "add_findings:check", "set:next_session=repair"),
		r("B62", "ci_wait merging", "ci_fail", G{"source": "own", "rounds": "below", "repeat": "seen"}, HandedOff, "add_findings:check", "notify_handoff"),
		r("B63", "ci_wait merging", "ci_fail", G{"source": "own", "rounds": "at_cap", "repeat": "seen"}, HandedOff, "add_findings:check", "notify_handoff"),
		// D-304: a CI failure the coder has not been given gets one repair round even when the general
		// budget is spent (R-optdesk-107: two rounds went to check and review, the first CI failure was
		// handed off unseen). One per requirement, never after the owner's continue; the cost guard
		// still decides at dispatch.
		r("B107", "ci_wait merging", "ci_fail", G{"source": "own", "rounds": "at_cap", "repeat": "new", "counter": "below"}, Queued, "reset:ci_extensions", "inc:ci_extra_round", "add_findings:check", "set:next_session=repair"),
		r("B108", "ci_wait merging", "ci_fail", G{"source": "own", "rounds": "at_cap", "repeat": "new", "counter": "at_cap"}, HandedOff, "add_findings:check", "notify_handoff"),
		r("B114", "ci_wait merging", "ci_fail", G{"source": "base", "counter": "below"}, Waiting, "reset:ci_extensions", "inc:base_red_waits", "set:reason=base_red", "set:resume_stage=ci_wait"),
		r("B115", "ci_wait merging", "ci_fail", G{"source": "base", "counter": "at_cap"}, HandedOff, "notify_handoff"),
		// D-684: the Actions quota is used up. No counter: nothing hands off, the quota returns
		// with the monthly reset at the latest.
		r("B118", "ci_wait merging", "ci_fail", G{"source": "quota"}, Waiting, "reset:ci_extensions", "set:reason=ci_quota", "set:resume_stage=ci_wait", "notify_ci_quota"),
		r("B64", "ci_wait", "ci_progress", G{"counter": "below"}, CIWait, "extend_deadline", "inc:ci_extensions"),
		r("B65", "ci_wait", "ci_progress", G{"counter": "at_cap"}, HandedOff, "notify_handoff"),
		// D-362 1: the deadline passed and GitHub lists no check run for the head: one more
		// bound (the forge has no way to start a CI run, so there is nothing to re-trigger), then hand off.
		r("B109", "ci_wait", "deadline_passed", G{"counter": "below"}, CIWait, "extend_deadline", "inc:ci_never"),
		r("B110", "ci_wait", "deadline_passed", G{"counter": "at_cap"}, HandedOff, "notify_handoff"),
		r("B66", "ci_wait", "infra", G{"counter": "below"}, Waiting, "inc:infra", "set:reason=infra", "set:resume_stage=ci_wait"),
		r("B67", "ci_wait", "infra", G{"counter": "at_cap"}, HandedOff, "notify_handoff"),
		r("B70", "merging", "merged", nil, Done, "release_session_repo"),
		// D-362 4: in ci_wait the event is a pull request GitHub reports as not mergeable.
		r("B71", "ci_wait merging", "merge_conflict", G{"rounds": "below", "repeat": "new"}, Queued, "reset:ci_extensions", "inc:repair_rounds", "add_findings:check", "set:next_session=repair"),
		r("B72", "ci_wait merging", "merge_conflict", G{"rounds": "below", "repeat": "seen"}, HandedOff, "add_findings:check", "notify_handoff"),
		r("B73", "ci_wait merging", "merge_conflict", G{"rounds": "at_cap"}, HandedOff, "add_findings:check", "notify_handoff"),
		// D-298: the reviewer's approval could not be merged back into the requirement branch (a real
		// content conflict): repaired by the coder like a check failure, same counter and repeat guard.
		r("B103", "reviewing", "merge_back_conflict", G{"rounds": "below", "repeat": "new"}, Queued, "inc:repair_rounds", "add_findings:check", "set:next_session=repair"),
		r("B104", "reviewing", "merge_back_conflict", G{"rounds": "below", "repeat": "seen"}, HandedOff, "add_findings:check", "notify_handoff"),
		r("B105", "reviewing", "merge_back_conflict", G{"rounds": "at_cap"}, HandedOff, "add_findings:check", "notify_handoff"),
		r("B74", "merging", "guardrail_hit", G{"granted": "new"}, HoldGuardrail, "req_hold:owner:guardrail", "record_resume_stage", "create_owner_ask"),
		// D-709: only the owner can let a marked line through.
		r("B126", "checking", "mark_needs_owner", G{"counter": "at_cap"}, HoldPrivacy, "req_hold:owner:privacy", "record_resume_stage", "create_owner_ask"),
		// One round for new marks, not a repair round: a repeated failure does not hand off (D-709).
		r("B125", "checking", "mark_needs_owner", G{"counter": "below"}, Queued, "inc:mark_rounds", "set:next_session=continue", "add_findings:check"),
		r("B75", "merging", "ci_progress", G{"counter": "below"}, Merging, "extend_deadline", "inc:merge_waits"),
		r("B76", "merging", "ci_progress", G{"counter": "at_cap"}, HandedOff, "kill_run", "notify_handoff"),
		r("B133", "merging", "suite_unproven", G{"counter": "below"}, Checking, "inc:suite_rechecks", "start_check"),
		r("B134", "merging", "suite_unproven", G{"counter": "at_cap"}, hs, "notify_handoff"),
		r("B77", "merging", "base_moved", G{"counter": "below"}, CIWait, "inc:base_moves", "create_run:ci_watch"),
		r("B78", "merging", "base_moved", G{"counter": "at_cap"}, HandedOff, "notify_handoff"),
		r("B79", "merging", "infra", G{"counter": "below"}, Waiting, "inc:infra", "set:reason=infra", "set:resume_stage=merging"),
		r("B80", "merging", "infra", G{"counter": "at_cap"}, HandedOff, "notify_handoff"),
		r("B81", "ci_wait merging", "needs_action", nil, HandedOff, "notify_handoff"),
		r("B90", "hold_turns", "owner_continue", nil, Queued, "add_turn_ceiling", "set:next_session=continue", "release_hold"),
		r("B91", "hold_turns", "owner_split", nil, Dropped, "drop_requirement", "set:dropped_reason=owner_split", "kill_run"),
		r("B92", "hold_cost", "owner_raise_cost", G{"amount": "raises"}, "resume_stage", "set:cost_cap=owner", "release_hold"),
		r("B93", "hold_env", "owner_continue", nil, Queued, "set:next_session=continue", "release_hold"),
		r("B94", "hold_guardrail", "owner_grant", nil, Merging, "set:guardrail_approved_sha=head", "release_hold", "create_run:merge"),
		r("B122", "hold_privacy", "owner_mark_ok", nil, Checking, "release_hold", "start_check"),
		r("B123", "hold_privacy", "owner_mark_real", G{"rounds": "below"}, Queued, "inc:repair_rounds", "set:next_session=continue", "add_findings:check", "release_hold"),
		// After the owner's continue no coder is started again (inv13): a hand-off.
		r("B124", "hold_privacy", "owner_mark_real", G{"rounds": "at_cap"}, HandedOff, "add_findings:check", "release_hold", "notify_handoff"),
		// D-720: "it is real" after the approval, before the merge. The coder was due anyway in queued
		// and coding, so only the later states cost a repair round.
		r("B127", "queued", "owner_mark_revoked", nil, "same", "kill_run", "add_findings:check"),
		r("B128", "coding", "owner_mark_revoked", nil, Queued, "kill_run", "set:next_session=continue", "add_findings:check"),
		r("B129", "checking reviewing ci_wait merging waiting "+holds, "owner_mark_revoked", G{"rounds": "below"}, Queued, "kill_run", "reset:ci_extensions", "inc:repair_rounds", "set:next_session=continue", "add_findings:check", "release_hold"),
		r("B130", "checking reviewing ci_wait merging waiting "+holds, "owner_mark_revoked", G{"rounds": "at_cap"}, HandedOff, "kill_run", "add_findings:check", "release_hold", "notify_handoff"),
		r("B131", hs, "owner_mark_revoked", nil, "same", "add_findings:check"),
		r("B132", "hold_privacy", "owner_mark_reask", nil, Checking, "release_hold", "start_check"),
		r("B98", "hold_review", "owner_continue", G{"cost": "ok"}, Reviewing, "reset:bad_result", "release_hold", "create_run:reviewer"),
		r("B100", "hold_review", "owner_continue", G{"cost": "over"}, HoldCost, "req_hold:owner:cost", "set:resume_stage=reviewing", "create_owner_ask"),
		r("B95", holds+" "+hs, "deadline_passed", G{"reminded": "no"}, "same", "remind_owner", "inc:hold_reminders"),
		r("B96", holds+" "+hs, "deadline_passed", G{"reminded": "yes"}, "same"),
		r("B08", hs, "owner_continue", G{"plan": "pending"}, Queued, "set:plan=done", "set:next_session=initial", "release_hold"),
		r("B97", hs, "owner_continue", G{"plan": "done", "from": "other", "branch": "moved"}, Checking, "set:repair_rounds=cap", "set:post_handoff=true", "start_check", "release_hold"),
		r("B101", hs, "owner_continue", G{"plan": "done", "from": "other", "branch": "unchanged"}, Queued, "set:repair_rounds=retry", "set:next_session=repair", "release_hold"),
		// D-291: a hand-off from coding means the coder never produced an accepted result: continue starts
		// a coder again (same session, the stop reason in its brief), whatever the branch head says.
		r("B102", hs, "owner_continue", G{"plan": "done", "from": "coding"}, Queued, "set:next_session=continue", "release_hold"),
		// D-298: a hand-off caused by a real content conflict with the default branch is retried through the
		// coder (merge the default branch, resolve), never by running check on the unchanged head: that hits
		// the same conflict, finds the rounds at the cap and hands off again. One fresh round, like B101.
		r("B106", hs, "owner_continue", G{"plan": "done", "from": "conflict"}, Queued, "set:repair_rounds=retry", "set:next_session=repair", "release_hold"),
		// D-741: only a rewrite by the pusher clears a refusal of published
		// commits: CI and the merge gate look again, no session runs.
		r("B135", hs, "owner_continue", G{"plan": "done", "from": "published"}, CIWait, "set:repair_rounds=spent", "set:post_handoff=true", "create_run:ci_watch", "release_hold"),
		// D-368: a hand-off foreman itself caused is tried once more by every new release.
		r("B111", hs, "new_release", G{"fault": "resumable", "from": "coding"}, Queued, "set:next_session=continue", "reset:infra", "reset:silent", "set:resumed=release", "release_hold"),
		r("B112", hs, "new_release", G{"fault": "resumable", "from": "other"}, Checking, "start_check", "reset:infra", "reset:silent", "set:resumed=release", "release_hold"),
		r("B121", hs, "owner_revise", nil, Queued, "start_over", "close_findings", "set:next_session=part", "release_hold"),
		r("B99", allLive, "owner_drop", nil, Dropped, "kill_run", "drop_requirement", "release_session_repo"),
	}
}
