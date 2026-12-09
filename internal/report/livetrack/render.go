package livetrack

import (
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

const dayLayout = "2006-01-02 15:04"

// Render is the owner's answer to "did requirement X finish properly" (D-363),
// in Chinese: what it is, what changed, the verdict, the proof of each
// acceptance item, the live version, and for a requirement not done how long it
// has been there and what happens next. loc is the zone of the printed times.
func Render(v Verdict, now time.Time, loc *time.Location) string {
	var b strings.Builder
	at := func(t time.Time) string {
		if t.IsZero() {
			return "未记录"
		}
		return t.In(loc).Format(dayLayout)
	}
	fmt.Fprintf(&b, "%s「%s」\n", v.ID, v.Title)
	if goal, _, _ := strings.Cut(strings.TrimSpace(v.Goal), "\n"); goal != "" {
		fmt.Fprintf(&b, "目标：%s\n", goal)
	}
	b.WriteString("改了什么：")
	var what []string
	if v.PR > 0 {
		what = append(what, fmt.Sprintf("PR #%d", v.PR))
	}
	if v.MergeSHA != "" {
		what = append(what, "合并提交："+short(v.MergeSHA))
	}
	if mods := modulesOf(v.Files); len(mods) > 0 {
		what = append(what, "涉及模块："+strings.Join(mods, "、"))
	}
	if len(what) == 0 {
		what = append(what, "尚无合并的改动")
	}
	b.WriteString(strings.Join(what, "；") + "\n")
	fmt.Fprintf(&b, "提交时间：%s\n判定：%s\n", at(v.Submitted), KindLabel(v.Kind))
	b.WriteString("验收：\n")
	for _, p := range v.Proofs {
		fmt.Fprintf(&b, "  %s：%s\n", p.ID, p.Text)
	}
	if len(v.Proofs) == 0 {
		b.WriteString("  （无验收项）\n")
	}
	switch {
	case v.Live:
		fmt.Fprintf(&b, "线上版本：%s，上线时间：%s\n", short(v.LiveCommit), at(v.LiveAt))
	case v.Merged:
		b.WriteString("线上版本：尚未带上该合并\n")
	}
	if v.Kind != KindDone {
		if !v.Since.IsZero() {
			fmt.Fprintf(&b, "已持续 %s（自 %s）\n", Age(now.Sub(v.Since)), at(v.Since))
		}
		if v.Next != "" {
			label := "下一步"
			if v.Kind == KindNeedsOwner {
				label = "需要你决定"
			} else if v.Kind == KindFailedOrDropped {
				label = "原因"
			}
			fmt.Fprintf(&b, "%s：%s\n", label, v.Next)
		}
	}
	return b.String()
}

// modulesOf is the directories the merged files lie in (first two path
// segments), sorted and without repeats.
func modulesOf(files []string) []string {
	var out []string
	for _, f := range files {
		d := path.Dir(f)
		if parts := strings.Split(d, "/"); len(parts) > 2 {
			d = strings.Join(parts[:2], "/")
		}
		if d != "." && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	slices.Sort(out)
	return out
}
