package model

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// ReqContextRunes bounds title plus goal in an owner notice (D-363).
const ReqContextRunes = 60

// ReqLine writes an owner notice about one requirement (D-363): the id and the
// title, the notice text, and a context tail with the goal (first line, cut so
// title and goal together stay within ReqContextRunes) and the pull request
// number. A part that is unknown is left out, so the owner sees at least the id.
func ReqLine(id, title, goal string, pr int, text string) string {
	title = cutRunes(strings.TrimSpace(title), ReqContextRunes)
	head := id
	if title != "" {
		head += " 「" + title + "」"
	}
	goal, _, _ = strings.Cut(strings.TrimSpace(goal), "\n")
	goal = strings.TrimSpace(goal)
	var parts []string
	if left := ReqContextRunes - utf8.RuneCountInString(title); goal != "" && left > 0 {
		if utf8.RuneCountInString(goal) > left {
			goal = cutRunes(goal, left-1) + "…"
		}
		parts = append(parts, "目标："+goal)
	}
	if pr > 0 {
		parts = append(parts, fmt.Sprintf("PR #%d", pr))
	}
	if len(parts) == 0 {
		return head + text
	}
	return head + text + "〔" + strings.Join(parts, "；") + "〕"
}

func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}
