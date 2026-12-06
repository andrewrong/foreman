package digest

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

func weekday(d time.Weekday) string {
	return [...]string{"周日", "周一", "周二", "周三", "周四", "周五", "周六"}[d]
}

func phaseText(phase string) string {
	switch phase {
	case "planning":
		return "规划中"
	case "building":
		return "开发中"
	case "integrating":
		return "合并中"
	case "parked":
		return "已搁置"
	case "stalled":
		return "停滞"
	case "tracking":
		return "跟踪中"
	}
	return validate.PhaseLabel(phase)
}

func stateText(state string) string {
	switch state {
	case "queued":
		return "排队"
	case "running":
		return "运行"
	case "waiting":
		return "等待"
	}
	return state
}

// render lays the facts out as one message. Projects come in name order; a
// project with nothing to say still gets its line with the costs, so the
// owner sees it was looked at.
func render(now time.Time, facts map[string]*Facts, quota []Quota, docs string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "每日简报 %s（%s）\n", now.Format("2006-01-02"), weekday(now.Weekday()))
	names := sortedProjects(facts)
	if len(names) == 0 {
		b.WriteString("\n没有登记的项目。\n")
	}
	for _, p := range names {
		projectText(&b, facts[p])
	}
	if len(quota) > 0 {
		b.WriteString("\n模型额度\n")
		for _, q := range quota {
			line := fmt.Sprintf("  %s 剩余 %d%%", q.Name, q.Remaining)
			if !q.ResetsAt.IsZero() {
				line += "，重置于 " + q.ResetsAt.In(now.Location()).Format("01-02 15:04")
			}
			b.WriteString(line + "\n")
		}
	}
	b.WriteString(docs)
	return clip(b.String())
}

func projectText(b *strings.Builder, f *Facts) {
	fmt.Fprintf(b, "\n【%s】", f.Project)
	if f.Tracking {
		b.WriteString("（只跟踪）")
	}
	b.WriteString("\n")
	if f.LiveTracked {
		section(b, "昨天上线", len(f.Live), func(i int) string { return itemText(f.Live[i]) })
		section(b, "已合并未上线", len(f.Unlived), func(i int) string { return itemText(f.Unlived[i]) })
	} else {
		section(b, "昨天合并", len(f.Merged), func(i int) string { return itemText(f.Merged[i]) })
	}
	section(b, "进行中", len(f.Active), func(i int) string {
		it := f.Active[i]
		return itemText(it) + " — " + stageText(it)
	})
	section(b, "等你处理", len(f.Waiting), func(i int) string {
		w := f.Waiting[i]
		s := w.ReqID + " " + w.Ref
		if w.Text != "" {
			s += " " + oneLine(w.Text, 60)
		}
		return s
	})
	section(b, "因 foreman 缺陷暂停（等修复，不耗费用）", len(f.Held), func(i int) string {
		w := f.Held[i]
		if w.Text == "" {
			return w.ReqID
		}
		return w.ReqID + " " + oneLine(w.Text, 60)
	})
	for i, h := range f.DevHolds { // technical holds: told, never asked (D-144)
		if i == MaxPerSection {
			fmt.Fprintf(b, "  开发会话处理中：另有 %d 项未列出\n", len(f.DevHolds)-MaxPerSection)
			break
		}
		fmt.Fprintf(b, "  %s\n", devHoldText(h))
	}
	section(b, "超过 3 天无变化", len(f.Stalled), func(i int) string {
		it := f.Stalled[i]
		return "[停滞] " + itemText(it) + fmt.Sprintf("（%d 天）", int((it.Idle+12*time.Hour)/(24*time.Hour)))
	})
	fmt.Fprintf(b, "  费用 昨天 $%.2f（%d 次）本周 $%.2f（%d 次）\n", f.CostYesterday, f.RunsYesterday, f.CostWeek, f.RunsWeek)
	if f.ReviewWeek.Runs > 0 { // D-155: before and after the review packet can be compared
		fmt.Fprintf(b, "  评审 昨天 %s 本周 %s\n", reviewText(f.ReviewYesterday), reviewText(f.ReviewWeek))
	}
}

// reviewText is "<n> 次，平均新写入缓存 <k>k token，$<cost>（步骤 a 次均 xk / 整合 b 次均 yk / 修复 c 次均 zk）".
func reviewText(r ReviewStats) string {
	if r.Runs == 0 {
		return "0 次"
	}
	var kinds []string
	for _, k := range []struct{ key, name string }{{"step", "步骤"}, {"integrate", "整合"}, {"fix", "修复"}} {
		if t := r.ByType[k.key]; t != nil {
			kinds = append(kinds, fmt.Sprintf("%s %d 次均 %dk", k.name, t.Runs, t.AvgCacheWrite()/1000))
		}
	}
	return fmt.Sprintf("%d 次，平均新写入缓存 %dk token，$%.2f（%s）", r.Runs, r.AvgCacheWrite()/1000, r.Cost, strings.Join(kinds, " / "))
}

// section writes "<title>（n）" and at most MaxPerSection lines; an empty
// section is left out, a cut one says how many were left out.
func section(b *strings.Builder, title string, n int, line func(i int) string) {
	if n == 0 {
		return
	}
	fmt.Fprintf(b, "  %s（%d）\n", title, n)
	for i := 0; i < n && i < MaxPerSection; i++ {
		fmt.Fprintf(b, "    · %s\n", line(i))
	}
	if n > MaxPerSection {
		fmt.Fprintf(b, "    · 另有 %d 项未列出\n", n-MaxPerSection)
	}
}

func itemText(it Item) string {
	if it.Title == "" {
		return it.ID
	}
	return it.ID + " " + oneLine(it.Title, 60)
}

func stageText(it Item) string {
	s := phaseText(it.Phase)
	if it.Stage != "" {
		st, stage, _ := strings.Cut(it.Stage, "/")
		s += "，" + stage + " " + stateText(st)
	}
	if it.Hold != "" && it.Hold != "none" {
		s += "，hold=" + it.Hold
	}
	return s
}

// oneLine folds line breaks and cuts to n characters.
func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// clip keeps the message inside Telegram's limit, cutting at a line end.
func clip(s string) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	cut := string(r[:maxRunes])
	if i := strings.LastIndex(cut, "\n"); i > 0 {
		cut = cut[:i]
	}
	return cut + "\n（内容过长，后面的部分未列出）\n"
}
