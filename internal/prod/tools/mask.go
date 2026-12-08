package tools

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/privguard"
)

// mask masks text line by line, sends one owner notice when anything was
// masked, and returns the masked text and the number of replacements.
func (b *Broker) mask(ctx context.Context, r Request, m *privguard.Masker, text string) (string, int) {
	lines := strings.Split(text, "\n")
	var hitLines []int
	kinds := map[string]bool{}
	total := 0
	for i, l := range lines {
		out, ks := m.Mask(l)
		if len(ks) == 0 {
			continue
		}
		lines[i] = out
		hitLines = append(hitLines, i+1)
		total += len(ks)
		for _, k := range ks {
			kinds[k] = true
		}
	}
	if total == 0 {
		return text, 0
	}
	if b.Notice != nil {
		target := r.Target
		if target == "" {
			target = r.Tool
		}
		msg := fmt.Sprintf("%s 的 %s 泄漏了 %s 类密钥（共 %d 处），建议轮换并修复写入点",
			target, place(r.Tool, hitLines), kindList(kinds), total)
		_ = b.Notice(ctx, b.subject(r.Project, target), msg)
	}
	return strings.Join(lines, "\n"), total
}

func kindList(kinds map[string]bool) string {
	var ks []string
	for k := range kinds {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return strings.Join(ks, "、")
}

// place names where in the output the hits were: output line 1 of a sql
// result is the column header.
func place(tool string, lines []int) string {
	switch tool {
	case "log":
		return "日志行号 " + span(lines)
	case "http":
		return "响应体行号 " + span(lines)
	case "sql":
		if lines[0] == 1 {
			rest := lines[1:]
			if len(rest) == 0 {
				return "列名"
			}
			return "列名与行号 " + span(rest)
		}
		return "行号 " + span(lines)
	}
	return "输出行号 " + span(lines)
}

func span(lines []int) string {
	if len(lines) == 1 || lines[0] == lines[len(lines)-1] {
		return fmt.Sprint(lines[0])
	}
	return fmt.Sprintf("%d-%d", lines[0], lines[len(lines)-1])
}
