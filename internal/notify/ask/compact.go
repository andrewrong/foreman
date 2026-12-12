package ask

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// MaxCompactRunes is the budget of one Telegram ask (D-134 4): the message
// text and the button labels together, counted in characters.
const MaxCompactRunes = 1200

const truncatedNote = "（完整内容见 foreman status）"

// compactText is the Telegram form of a structured ask: the category label,
// the title, the situation, and every option as label and effect with the
// recommended one marked. Facts and inferred are left out; foreman status
// shows them. When the whole would exceed MaxCompactRunes the situation is
// cut and says where the full text is.
func (a Ask) compactText(action string) string {
	var tail strings.Builder
	tail.WriteString("\n选项：")
	for _, o := range a.Options {
		mark := "· "
		if o.ID == a.Recommended {
			mark = "★ 推荐 "
		}
		tail.WriteString("\n" + mark + o.Label)
		if o.Effect != "" {
			tail.WriteString(" — " + o.Effect)
		}
	}
	tail.WriteString("\n" + action)
	head := fmt.Sprintf("[%s %s] %s（%s）\n现状：", a.Category, model.CategoryLabel(a.Category), a.Title, a.ID)

	budget := MaxCompactRunes - utf8.RuneCountInString(head) - utf8.RuneCountInString(tail.String())
	for _, o := range a.Options {
		budget -= utf8.RuneCountInString(a.ButtonLabel(o))
	}
	sit := a.Situation
	if utf8.RuneCountInString(sit) > budget {
		keep := budget - utf8.RuneCountInString(truncatedNote) - 1
		if keep < 0 {
			keep = 0
		}
		sit = string([]rune(sit)[:keep]) + "…" + truncatedNote
	}
	return head + sit + tail.String()
}
