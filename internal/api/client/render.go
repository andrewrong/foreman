package client

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

// section writes a titled block of indented lines, nothing when there are none.
func section(b *strings.Builder, title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s\n", title)
	for _, l := range lines {
		fmt.Fprintf(b, "  %s\n", l)
	}
}

// Render is the plain-text layout of `foreman status`. Section order and
// headings are fixed; ages are relative to st.Now, and the clock line and the
// cost windows use loc.
func Render(st server.Status, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	fmt.Fprintf(&b, "foreman status  %s\n", st.Now.In(loc).Format("2006-01-02 15:04:05 -0700"))
	b.WriteString(daemonLine(st))
	b.WriteString("\n")
	if st.Tier != "" {
		fmt.Fprintf(&b, "\n%s\n", st.Tier)
	}
	if st.Breaker != "" {
		fmt.Fprintf(&b, "\n全局熔断：%s，所有项目暂停派发\n", st.Breaker)
	}

	if d := st.Drain; d != nil {
		b.WriteString(drainText(d, loc))
	}

	b.WriteString("\nstartup checks\n")
	switch {
	case !st.StartupKnown:
		b.WriteString("  unavailable (daemon is not running)\n")
	case len(st.Startup) == 0:
		b.WriteString("  none\n")
	default:
		for _, l := range st.Startup {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}

	if st.Tools != "" {
		fmt.Fprintf(&b, "\n%s\n", st.Tools)
	}

	section(&b, "配置", st.Config)
	section(&b, "项目目录", st.Checkouts)
	section(&b, "项目缓存", st.Caches)
	section(&b, "隐私复查", st.Privacy)
	section(&b, "隐私门禁", st.Gates)
	section(&b, "定时任务", st.Jobs)
	section(&b, "项目体检", st.Health)
	section(&b, "项目接入（隐私项）", st.Onboarding)

	if len(st.Issues) > 0 {
		b.WriteString("\nforeman 自身问题\n")
		for _, l := range st.Issues {
			fmt.Fprintf(&b, "  %s\n", l)
		}
	}

	if st.DBUnavailable != "" {
		fmt.Fprintf(&b, "\ndatabase unavailable: %s\n", st.DBUnavailable)
		return b.String()
	}

	projectSections(&b, st, loc)
	resourceSection(&b, st, loc)

	if len(st.Rejections) > 0 {
		fmt.Fprintf(&b, "\n近 24 小时被拒绝的需求草稿（%d）\n", len(st.Rejections))
		for _, r := range st.Rejections {
			fmt.Fprintf(&b, "  %s  %s  %s\n", ago(st.Now, r.At), r.Subject, r.Message)
		}
	}

	if st.L0Waivers > 0 {
		fmt.Fprintf(&b, "\n近 24 小时 coder 豁免 L0 检查 %d 次（l0_waiver）\n", st.L0Waivers)
	}

	b.WriteString("\ncost (USD, local time, week starts Monday)\n")
	fmt.Fprintf(&b, "  today  $%.2f  (%d runs)\n", st.Cost.TodayUSD, st.Cost.TodayRuns)
	fmt.Fprintf(&b, "  week   $%.2f  (%d runs)\n", st.Cost.WeekUSD, st.Cost.WeekRuns)
	return b.String()
}

// drainText says why nothing is dispatched while keeper deploys (D-140).
func drainText(d *server.DrainInfo, loc *time.Location) string {
	state := "等进程内的检查与合并结束后切换"
	if d.Ready {
		state = "已排空，即将切换"
	}
	text := fmt.Sprintf("\n部署排空中：不派发新会话，%s（运行中的会话继续，切换后接管", state)
	if !d.Until.IsZero() {
		text += fmt.Sprintf("；%s 前没有切换则恢复派发", d.Until.In(loc).Format("01-02 15:04"))
	}
	text += "）\n"
	for _, w := range d.WaitingOn {
		text += "  等待：" + w + "\n"
	}
	return text
}

func daemonLine(st server.Status) string {
	hb := "no heartbeat"
	if !st.HeartbeatAt.IsZero() {
		hb = "last heartbeat " + ago(st.Now, st.HeartbeatAt)
	}
	switch st.Daemon {
	case server.DaemonUp:
		return "daemon: up  " + hb
	case server.DaemonStalled:
		return "daemon: NOT RUNNING? it answers but the heartbeat is stale  " + hb
	default:
		return "daemon: DOWN (not running)  " + hb + "\nshowing what the database holds; it may be out of date"
	}
}

func stepText(r server.Req, loc *time.Location) string {
	s := "no step"
	if r.Step != "" {
		s = fmt.Sprintf("step %s %s/%s", r.Step, r.State, r.Stage)
		if r.Reason != "" {
			s += " (" + r.Reason + ")"
		}
	}
	if r.BPReason == "ci_quota" {
		since := ""
		if !r.CIQuotaSince.IsZero() {
			since = "自 " + r.CIQuotaSince.In(loc).Format("01-02 15:04") + " 起，"
		}
		s += "  等待：很可能是 Actions 免费额度用完或账单问题（" + since + "会自动重试；马上重试：foreman continue " + r.ID + "）"
	}
	if r.WaitCause != "" {
		s += "  未开工：" + r.WaitCause
	}
	if r.Hold != "" && r.Hold != "none" {
		s += "  hold=" + r.Hold
	}
	if r.Note != "" {
		s += "  最近一次无效结果：" + r.Note
	}
	if r.Stuck != "" {
		s += fmt.Sprintf("  卡住：连续 %d 次出错：%s", r.StuckCount, r.Stuck)
	}
	if r.GateWait != "" {
		s += "  合并闸门等待：" + r.GateWait + gateWaitMeaning(r.GateWait)
	}
	return s
}

// gateWaitMeaning explains the first Gate reason code for the owner (D-358).
func gateWaitMeaning(reason string) string {
	code, _, _ := strings.Cut(reason, ":")
	switch code {
	case "red_base":
		return "（主分支检查为红，修复前不合并）"
	case "slot_full":
		return "（合并槽被占用）"
	case "stale", "unmeasured":
		return "（主分支健康读数过期或缺失，等待下一次刷新）"
	}
	return ""
}

func ago(now, t time.Time) string {
	if t.IsZero() {
		return "never"
	}
	return dur(now.Sub(t)) + " ago"
}

func until(now, t time.Time) string {
	if d := t.Sub(now); d > 0 {
		return "due in " + dur(d)
	}
	return "overdue " + dur(now.Sub(t))
}

// dur renders d with its two largest units: 45s, 3m12s, 2h05m, 1d04h.
func dur(d time.Duration) string {
	d = d.Round(time.Second)
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d/time.Minute), int(d%time.Minute/time.Second))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh%02dm", int(d/time.Hour), int(d%time.Hour/time.Minute))
	default:
		return fmt.Sprintf("%dd%02dh", int(d/(24*time.Hour)), int(d%(24*time.Hour)/time.Hour))
	}
}
