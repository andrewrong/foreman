package ops

import "unicode/utf8"

// GitHub's documented limits on the free text foreman sends (D-196). A text
// over them is answered with 422, which no retry clears, so the boundary cuts
// the text instead: the head is kept, a tail says it was cut.
const (
	MaxBodyChars  = 65536 // PR body, issue body, comment body
	MaxTitleChars = 256   // PR and issue title
)

const truncatedTail = "\n\n…truncated: content over GitHub's length limit was cut (内容过长，已截断)"

// LimitBody cuts s to MaxBodyChars characters, tail included.
func LimitBody(s string) string { return limit(s, MaxBodyChars) }

// LimitTitle cuts s to MaxTitleChars characters with an ellipsis, on one line.
func LimitTitle(s string) string {
	if utf8.RuneCountInString(s) <= MaxTitleChars {
		return s
	}
	r := []rune(s)
	return string(r[:MaxTitleChars-1]) + "…"
}

func limit(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	keep := max - utf8.RuneCountInString(truncatedTail)
	return string([]rune(s)[:keep]) + truncatedTail
}
