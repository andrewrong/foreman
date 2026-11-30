package decide

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// ForemanAsk is the structured owner question of the hold (D-134, category F):
// wait for the fix (recommended, the default), drop the requirement, and
// continue with the workaround only when the session gave one.
func ForemanAsk(reqID string, h model.ForemanHold) *AskContent {
	situation := h.Reason
	if h.Again {
		situation = "上次修复没有解决。" + situation
	}
	opts := []AskOption{
		{ID: "wait", Label: "等 foreman 修复", Effect: "需求保持暂停，不耗费用；foremand 新版本启动后自动恢复一次"},
		{ID: "drop", Label: "放弃该需求", Effect: "需求结束，已完成的改动不会合并"},
	}
	if h.Workaround != "" {
		opts = append(opts, AskOption{ID: "workaround", Label: "按绕过办法继续",
			Effect: TruncRunes("按会话给出的办法恢复派发：", model.AskEffectMax/2) + TruncRunes(h.Workaround, model.AskEffectMax/2)})
	}
	a := &AskContent{Category: "F", Title: TruncRunes("foreman 缺陷：需求 "+reqID+" 已暂停", model.AskTitleMax),
		Situation: TruncRunes(situation, model.AskSituationMax), Options: opts, Recommended: "wait",
		What:    "需求 " + reqID + " 被 foreman 自身的缺陷挡住，任何开发会话都改不了",
		Changes: "暂停期间不派发会话，不消耗重试与费用", Checked: "会话的 foreman_defect 报告"}
	if h.Evidence != "" {
		a.Facts = []AskFact{{Text: h.Evidence, Source: "会话 result.json foreman_defect.evidence"}}
	}
	return a
}

// Limits of the log tail kept in a finding.
const (
	maxLogLines = 80
	maxLogBytes = 8000
)

// TailLines keeps the last maxLogLines lines and at most maxLogBytes bytes.
func TailLines(s string) string {
	s = strings.TrimRight(s, "\n")
	lines := strings.Split(s, "\n")
	if len(lines) > maxLogLines {
		lines = lines[len(lines)-maxLogLines:]
	}
	s = strings.Join(lines, "\n")
	if len(s) > maxLogBytes {
		s = s[len(s)-maxLogBytes:]
		for !utf8.ValidString(s) { // do not start in the middle of a rune
			s = s[1:]
		}
	}
	return s
}

// SplitList splits a comma-separated effect argument, dropping blanks.
func SplitList(arg string) []string {
	var out []string
	for _, p := range strings.Split(arg, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ParseDays parses "7d" style durations; other durations use time.ParseDuration.
func ParseDays(arg string) (time.Duration, error) {
	if n, ok := strings.CutSuffix(arg, "d"); ok {
		days, err := strconv.Atoi(n)
		if err != nil || days < 1 {
			return 0, fmt.Errorf("bad duration %q", arg)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	return time.ParseDuration(arg)
}
