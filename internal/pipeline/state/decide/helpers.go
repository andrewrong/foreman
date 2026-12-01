package decide

import "slices"

func IsTriggerEvent(name string) bool {
	return slices.Contains([]string{"replan_trigger", "rescue_trigger", "owner_trigger", "foreman_trigger"}, name)
}

// HoldPriority orders triggers: owner > foreman > rescue > replan.
func HoldPriority(trigger string) int {
	switch trigger {
	case "owner_trigger":
		return 4
	case "foreman_trigger":
		return 3
	case "rescue_trigger":
		return 2
	}
	return 1
}

// DefaultOptions are the choices offered when the event gives none.
func DefaultOptions(hitem, subject, reqID string) []AskOption {
	resume := AskOption{ID: "resume", Label: "resume"}
	drop := AskOption{ID: "drop", Label: "terminate requirement"}
	switch hitem {
	case "H6":
		return []AskOption{{ID: "grant", Label: "grant"}, {ID: "deny", Label: "deny"}}
	case "H5":
		return []AskOption{resume, {ID: "replan", Label: "replan"}, drop}
	case "H7":
		if subject != reqID {
			return []AskOption{resume, {ID: "drop_step", Label: "drop this step"}, drop}
		}
	}
	return []AskOption{resume, drop}
}

// Kinds of an H6 ask (guard dimension ask_kind, D-170).
const (
	AskAccess    = "access"
	AskGuardrail = "guardrail"
)

// GuardrailOptions are the choices of the merge guardrail ask (S47): grant
// approves the pull request's head (H21), replan (H15) and drop (H16) leave
// the guardrail alone. Deny is not offered: sending the step back to merge
// would hit the same guardrail with the same head again.
func GuardrailOptions() []AskOption {
	return []AskOption{
		{ID: "grant", Label: "批准合并", Effect: "批准当前提交；之后提交变了会再次询问"},
		{ID: "replan", Label: "重新规划", Effect: "不合并，让 planner 重新规划，避开受保护的路径"},
		{ID: "drop", Label: "终止需求"},
	}
}

// AskKindOf is the kind of an ask from its options: the guardrail ask is the
// only one that offers replan next to grant.
func AskKindOf(opts []AskOption) string {
	has := func(id string) bool { return slices.ContainsFunc(opts, func(o AskOption) bool { return o.ID == id }) }
	if has("grant") && has("replan") {
		return AskGuardrail
	}
	return AskAccess
}
