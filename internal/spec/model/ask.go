package model

// OwnerAsk is the structured owner question of D-134: what a rescuer writes
// in result.ask and what the owner ask carries from there to Telegram and
// foreman status.
type OwnerAsk struct {
	Category    string      `json:"category"` // A..F, see AskCategories
	Title       string      `json:"title"`
	Situation   string      `json:"situation"`
	Options     []AskOption `json:"options"`
	Recommended string      `json:"recommended"` // an option id
	Facts       []AskFact   `json:"facts"`
	Inferred    []string    `json:"inferred"`
}

// AskOption is one choice of an owner ask. Effect (what happens after the
// choice, and the cost) is empty for asks the program raises by itself.
type AskOption struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Effect string `json:"effect,omitempty"`
}

// AskFact is a verified statement with its source (code location, log line or
// query); statements without one belong in OwnerAsk.Inferred.
type AskFact struct {
	Text   string `json:"text"`
	Source string `json:"source"`
}

// Limits of D-134 1, in characters (runes).
const (
	AskTitleMax     = 60
	AskSituationMax = 300
	AskLabelMax     = 20
	AskEffectMax    = 120
)

// CategoryLabel is the Chinese label the owner sees for category code, "" when
// it is not one of the kinds only the owner may decide (D-123 2): A permissions,
// B data, C irreversible or external, D cost, E scope, F guardrails.
func CategoryLabel(code string) string {
	switch code {
	case "A":
		return "权限"
	case "B":
		return "数据"
	case "C":
		return "不可逆或对外"
	case "D":
		return "费用"
	case "E":
		return "范围"
	case "F":
		return "护栏"
	}
	return ""
}

// HItemCategory is the fixed category of an ask the program raises itself
// (D-134 3), by the H item that triggered it. "" for an unknown item.
func HItemCategory(h string) string {
	switch h {
	case "H1": // intent is ambiguous: the owner picks what the requirement means
		return "E"
	case "H2": // credentials or account configuration
		return "A"
	case "H3": // irreversible operations on data or public interfaces
		return "B"
	case "H4": // cost above the hold line
		return "D"
	case "H5": // rescues failed: the owner chooses between going on and dropping the work
		return "E"
	case "H6": // guardrail paths changed (access requests share the item)
		return "F"
	case "H7": // infrastructure failure at its cap: resume or drop the step
		return "E"
	}
	return ""
}
