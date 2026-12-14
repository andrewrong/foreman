package lifecycle

import (
	"context"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// maxGuidanceRunes bounds the guidance one answer can put into a coder's context.
const maxGuidanceRunes = 2000

type guidanceKey struct{}

// WithGuidance carries the --reason of an owner answer (D-439) to OwnerAnswer,
// which stores it on the answered ask; the scheduler shows it to the
// requirement's next coder Run. Blank text returns ctx unchanged.
func WithGuidance(ctx context.Context, text string) context.Context {
	if strings.TrimSpace(text) == "" {
		return ctx
	}
	return context.WithValue(ctx, guidanceKey{}, text)
}

// guidanceOf is the guidance WithGuidance put in ctx, redacted (C-09) and cut
// to maxGuidanceRunes; empty when there is none.
func guidanceOf(ctx context.Context) string {
	text, _ := ctx.Value(guidanceKey{}).(string)
	text = strings.TrimSpace(state.Redact(text))
	if r := []rune(text); len(r) > maxGuidanceRunes {
		text = string(r[:maxGuidanceRunes]) + "…"
	}
	return text
}
