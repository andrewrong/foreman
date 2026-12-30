package jobs

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// tell leaves the owner a note from the job unless one of its notes is still
// open. It reports whether the owner now has one.
func (r *Runner) tell(ctx context.Context, j schema.Job, text string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := note.Store{DB: r.env.work, Clock: r.env.clk}
	from := "job:" + j.Name
	open, err := s.Open(ctx)
	if err == nil {
		if slices.ContainsFunc(open, func(n note.Note) bool { return n.From == from }) {
			return true
		}
		_, err = s.Add(ctx, from, text)
	}
	if err != nil {
		r.env.log("job " + j.Name + ": note not written: " + err.Error())
	}
	return err == nil
}

func stamp(t time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "无"
	}
	return t.In(loc).Format("2006-01-02 15:04")
}

func verdict(st state) string {
	switch st.Result {
	case resultOK:
		return "成功"
	case resultFailed:
		if st.Code < 0 {
			return "失败（被信号终止）"
		}
		return "失败（退出码 " + strconv.Itoa(st.Code) + "）"
	case resultTimeout:
		return "超时（已终止整个进程组）"
	case resultUnstarted:
		return "无法启动"
	default:
		return "被中断（守护进程停止或重启，本次不补跑，结果可能不完整）"
	}
}

func failureText(j schema.Job, st state, o outcome) string {
	st.Result, st.Code = o.result, o.code
	loc := st.Start.Location()
	text := fmt.Sprintf("定时任务 %s %s。开始于 %s，上次成功：%s。", j.Name, verdict(st), stamp(st.Start, loc), stamp(st.Success, loc))
	if o.problem != "" {
		text += "\n原因：" + lastLines([]byte(o.problem))
	}
	if len(o.output) > 0 {
		text += "\n输出末尾：\n" + lastLines(o.output) + "\n完整输出：FOREMAN_HOME 下 " + logName(j.Name)
	}
	return text
}

func staleText(j schema.Job, st state) string {
	loc := st.Since.Location()
	now := "没有在运行"
	if st.Running {
		now = "仍在运行（开始于 " + stamp(st.Start, loc) + "）"
	}
	return fmt.Sprintf("定时任务 %s 超过两个周期没有成功。上次成功：%s，当前%s。", j.Name, stamp(st.Success, loc), now)
}

// Lines is each job's last run, result and next time, for "foreman status".
func (r *Runner) Lines(meta *sqlite.DB) []string {
	r.mu.Lock()
	cfg := r.cfg
	r.mu.Unlock()
	var out []string
	for _, j := range cfg {
		_, next := r.next(j.Name)
		loc := r.env.clk.Now().Location()
		var st state
		if err := meta.LoadMeta(context.Background(), metaPrefix+j.Name, &st); err != nil {
			out = append(out, j.Name+"：记录读取失败")
			continue
		}
		last := "尚未运行"
		switch {
		case st.Running:
			last = "运行中（开始于 " + stamp(st.Start, loc) + "）"
		case st.Result != "":
			last = "上次 " + stamp(st.Start, loc) + " " + verdict(st)
		}
		out = append(out, fmt.Sprintf("%s：%s；下次 %s", j.Name, last, stamp(next, loc)))
	}
	return out
}
