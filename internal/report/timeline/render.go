package timeline

import (
	"cmp"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const unrecorded = "未记录"

func dur(d time.Duration) string {
	d = d.Round(time.Second)
	switch {
	case d >= time.Hour:
		return fmt.Sprintf("%dh%02dm%02ds", int(d.Hours()), int(d.Minutes())%60, int(d.Seconds())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	}
	return fmt.Sprintf("%ds", int(d.Seconds()))
}

// Render prints the timeline in Chinese: the facts, one row per segment in
// time order, the totals per kind with their share, and what is not known.
func Render(t Timeline, loc *time.Location) string {
	if loc == nil {
		loc = time.UTC
	}
	at := func(x time.Time) string {
		if x.IsZero() {
			return unrecorded
		}
		return x.In(loc).Format("01-02 15:04:05")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "需求 %s 的时间去向\n", t.Req)
	if len(t.Segs) == 0 {
		b.WriteString("没有可用的记录，无法排出时间线。\n")
		return b.String()
	}
	state := "已合并"
	if t.InProgress {
		state = "进行中，算到现在"
	}
	fmt.Fprintf(&b, "起点 %s，终点 %s（%s），总计 %s\n", at(t.Start), at(t.End), state, dur(t.Total()))
	fmt.Fprintf(&b, "收下需求 %s；首个 Run 开始 %s", at(t.Accepted), at(t.FirstRun))
	if !t.Accepted.IsZero() && !t.FirstRun.IsZero() {
		fmt.Fprintf(&b, "（收下到开跑 %s）", dur(t.FirstRun.Sub(t.Accepted)))
	}
	fmt.Fprintf(&b, "；PR 打开 %s\n\n", at(t.PROpened))
	b.WriteString("开始            时长      去向          原因\n")
	totals := map[string]time.Duration{}
	for _, s := range t.Segs {
		d := s.End.Sub(s.Start)
		totals[s.Kind] += d
		fmt.Fprintf(&b, "%s  %-8s  %s  %s\n", at(s.Start), dur(d), pad(s.Kind, 12), s.Reason)
	}
	kinds := make([]string, 0, len(totals))
	for k := range totals {
		kinds = append(kinds, k)
	}
	sort.Slice(kinds, func(i, j int) bool {
		if totals[kinds[i]] != totals[kinds[j]] {
			return totals[kinds[i]] > totals[kinds[j]]
		}
		return kinds[i] < kinds[j]
	})
	b.WriteString("\n按去向合计\n")
	for _, k := range kinds {
		fmt.Fprintf(&b, "%s  %-9s %5.1f%%\n", pad(k, 12), dur(totals[k]), 100*float64(totals[k])/float64(t.Total()))
	}
	fmt.Fprintf(&b, "%s  %s  100.0%%\n", pad("合计", 12), dur(t.Total()))
	renderStages(&b, t)
	renderChecks(&b, t, loc)
	b.WriteString("\n合并到上线：未知（foreman 没有观测被管项目的线上版本）\n")
	if t.Accepted.IsZero() || t.PROpened.IsZero() {
		b.WriteString("说明：缺少收下时间或 PR 打开时间的需求早于这批记录，对应项显示“未记录”\n")
	}
	return b.String()
}

// pad pads to n display columns, counting a Chinese character as two.
func pad(s string, n int) string {
	w := 0
	for _, r := range s {
		if r > 0x2e80 {
			w += 2
		} else {
			w++
		}
	}
	if w >= n {
		return s
	}
	return s + strings.Repeat(" ", n-w)
}

// slowShown is how many commands of one check Run the report lists.
const slowShown = 5

// renderChecks lists, per check Run, its slowest commands (D-541 3): start
// offset from the first command, wall time and exit. A Run recorded before the
// times were kept says so.
func renderChecks(b *strings.Builder, t Timeline, loc *time.Location) {
	checks := slices.DeleteFunc(slices.Clone(t.Runs), func(r Run) bool { return r.Role != "check" })
	if len(checks) == 0 {
		return
	}
	b.WriteString("\n检查里最慢的命令（每次检查最多 5 条，含验收命令；起点是距该次检查第一条命令的偏移）\n")
	for _, r := range checks {
		fmt.Fprintf(b, "检查 %s（%s 开始）", r.ID, r.Start.In(loc).Format("01-02 15:04:05"))
		if len(r.Rec.Cmds) == 0 {
			b.WriteString("：未记录（旧记录没有存命令耗时）\n")
			continue
		}
		b.WriteString("\n")
		cmds := slices.Clone(r.Rec.Cmds)
		slices.SortStableFunc(cmds, func(a, b model.CmdTime) int { return cmp.Compare(b.DurMS, a.DurMS) })
		for _, c := range cmds[:min(len(cmds), slowShown)] {
			fmt.Fprintf(b, "  %-8s +%-8s 退出 %-3d CPU %s %s %s\n", dur(ms(c.DurMS)), dur(ms(c.StartMS)), c.Exit, pad(cpuText(c.CPUMS), 8), c.Phase, c.Label)
		}
	}
}
