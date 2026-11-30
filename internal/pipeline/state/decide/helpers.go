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
