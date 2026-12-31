package validate

// PhaseLabel maps a blueprint bp.state shown as a requirement phase
// (D-253, D-254) to its owner-facing label; any other phase prints as is.
func PhaseLabel(phase string) string {
	switch phase {
	case "drafted":
		return "待排队"
	case "queued":
		return "排队中"
	case "coding":
		return "编码中"
	case "checking":
		return "检查中"
	case "reviewing":
		return "评审中"
	case "ci_wait":
		return "等待 CI"
	case "merging":
		return "合并中"
	case "waiting":
		return "等待中"
	case "handed_off":
		return "已移交"
	case "hold_turns":
		return "暂停（轮数）"
	case "hold_cost":
		return "暂停（费用）"
	case "hold_review":
		return "暂停（评审）"
	case "hold_env":
		return "暂停（环境）"
	case "hold_privacy":
		return "暂停（放行标记）"
	case "hold_guardrail":
		return "暂停（护栏）"
	}
	return phase
}
