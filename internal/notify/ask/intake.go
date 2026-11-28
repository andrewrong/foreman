package ask

import (
	"context"
	"strings"
)

// Intake is the owner's conversation as the Telegram handler sees it
// (D-098). The daemon implements it over the scheduler; this package knows
// nothing about drafts. Every method returns the text to send back to the
// owner ("" for none) and an error only for a failure the owner cannot fix by
// writing again; a condition the owner caused (no draft yet, a stale button)
// is text, not an error.
type Intake interface {
	// New is "/new [project]".
	New(ctx context.Context, project string) (string, error)
	// Cancel is "/cancel".
	Cancel(ctx context.Context) (string, error)
	// Message is any other text from the owner's chat.
	Message(ctx context.Context, text string) (string, error)
	// Submit is a tap on [提交] under the reply of intake Run runID.
	Submit(ctx context.Context, runID string) (string, error)
}

// The two buttons under an intake reply that offers [提交]. The callback data
// carries the Run id only (Telegram allows 64 bytes): the Run names its draft.
const (
	intakePrefix = "intake|"
	// IntakeSubmit and IntakeContinue are the actions of the two buttons.
	IntakeSubmit   = "submit"
	IntakeContinue = "more"
)

// IntakeCallbackData encodes a tap on one of the two buttons.
func IntakeCallbackData(action, runID string) string { return intakePrefix + action + "|" + runID }

// IntakeCallbackPrefix is what the callback data of both buttons starts with.
func IntakeCallbackPrefix() string { return intakePrefix }

// ParseIntakeCallback decodes IntakeCallbackData.
func ParseIntakeCallback(data string) (action, runID string, ok bool) {
	rest, ok := strings.CutPrefix(data, intakePrefix)
	if !ok {
		return "", "", false
	}
	action, runID, ok = strings.Cut(rest, "|")
	return action, runID, ok && (action == IntakeSubmit || action == IntakeContinue) && runID != ""
}
