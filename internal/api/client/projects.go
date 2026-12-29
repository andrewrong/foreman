package client

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// projectSections writes the requirements, sessions and waiting sections.
// With the work of one project (or ids of no project) they stand alone as
// they always did; with several (D-100) they come grouped under a heading per
// project, in name order. The project of an item is the one in its id.
func projectSections(b *strings.Builder, st server.Status, loc *time.Location) {
	names := projectNames(st)
	if len(names) <= 1 {
		sections(b, st, loc)
		return
	}
	for _, p := range names {
		fmt.Fprintf(b, "\nproject %s\n", p)
		sub := st
		sub.Requirements, sub.Sessions, sub.Waiting = nil, nil, nil
		for _, r := range st.Requirements {
			if model.ProjectOf(r.ID) == p {
				sub.Requirements = append(sub.Requirements, r)
			}
		}
		for _, s := range st.Sessions {
			if model.ProjectOf(s.ReqID) == p {
				sub.Sessions = append(sub.Sessions, s)
			}
		}
		for _, w := range st.Waiting {
			if model.ProjectOf(w.ReqID) == p {
				sub.Waiting = append(sub.Waiting, w)
			}
		}
		sections(b, sub, loc)
	}
}

// projectNames lists the projects that have something in st, sorted.
func projectNames(st server.Status) []string {
	set := map[string]bool{}
	for _, r := range st.Requirements {
		set[model.ProjectOf(r.ID)] = true
	}
	for _, s := range st.Sessions {
		set[model.ProjectOf(s.ReqID)] = true
	}
	for _, w := range st.Waiting {
		set[model.ProjectOf(w.ReqID)] = true
	}
	var out []string
	for p := range set {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func sections(b *strings.Builder, st server.Status, loc *time.Location) {
	fmt.Fprintf(b, "\nrequirements (%d active)\n", len(st.Requirements))
	for _, r := range st.Requirements {
		fmt.Fprintf(b, "  %s  %s  %s  %s\n", r.ID, r.Priority, validate.PhaseLabel(r.Phase), stepText(r, loc))
		fmt.Fprintf(b, "      %q  last run %s%s\n", r.Title, ago(st.Now, r.LastRun), lastModelText(r))
		if len(r.WaitFor) > 0 {
			fmt.Fprintf(b, "      等待 %s 合并\n", strings.Join(r.WaitFor, "、"))
		}
		if len(r.WaitedBy) > 0 {
			fmt.Fprintf(b, "      被 %s 等待\n", strings.Join(r.WaitedBy, "、"))
		}
		if len(r.Gone) > 0 {
			fmt.Fprintf(b, "      前置 %s 已放弃或不存在，等待 owner 处理\n", strings.Join(r.Gone, "、"))
		}
	}

	fmt.Fprintf(b, "\nsessions (%d running)\n", len(st.Sessions))
	for _, s := range st.Sessions {
		m := s.Model
		if m == "" {
			m = "-"
		}
		fmt.Fprintf(b, "  %s  %s  %s  %s  elapsed %s%s\n", s.RunID, s.Role, m, s.ReqID, dur(st.Now.Sub(s.StartedAt)), procText(s))
	}

	var owner, dev []server.Wait
	for _, w := range st.Waiting {
		if w.Dev {
			dev = append(dev, w)
		} else {
			owner = append(owner, w)
		}
	}
	fmt.Fprintf(b, "\nwaiting on owner (%d)\n", len(owner))
	waitLines(b, st, owner)
	if len(dev) > 0 {
		fmt.Fprintf(b, "\n等待开发会话（%d）：foreman resume <需求> 继续，foreman cancel <需求> 放弃\n", len(dev))
		waitLines(b, st, dev)
	}
}

// askLines adds the full content of a structured ask under its line: the
// title, situation, options with effects, and the facts (with sources) and
// inferred statements that Telegram does not carry (D-134 4).
func askLines(b *strings.Builder, w server.Wait) {
	if w.Category == "" || w.Title == "" {
		return
	}
	fmt.Fprintf(b, "    [%s %s] %s\n", w.Category, model.CategoryLabel(w.Category), w.Title)
	fmt.Fprintf(b, "    现状：%s\n", w.Situation)
	for _, o := range w.Options {
		fmt.Fprintf(b, "    选项 %s：%s — %s\n", o.ID, o.Label, o.Effect)
	}
	for _, f := range w.Facts {
		fmt.Fprintf(b, "    事实：%s（来源：%s）\n", f.Text, f.Source)
	}
	for _, s := range w.Inferred {
		fmt.Fprintf(b, "    推断：%s\n", s)
	}
}

func waitLines(b *strings.Builder, st server.Status, ws []server.Wait) {
	for _, w := range ws {
		line := fmt.Sprintf("  %s  %s  %s", w.Kind, w.ReqID, w.Ref)
		if w.Text != "" {
			line += fmt.Sprintf("  %q", w.Text)
		}
		if !w.Deadline.IsZero() {
			line += "  " + until(st.Now, w.Deadline)
		}
		b.WriteString(line + "\n")
		askLines(b, w)
	}
}

// procText shows the process behind a session, so that nobody has to trust the
// recorded status: a session without a live process is flagged (D-148).
func procText(s server.Session) string {
	switch {
	case s.Status == "pending" && s.Launching:
		return "  启动中"
	case s.Status == "pending":
		return "  未启动"
	case s.Role == "check" || s.Role == "ci_watch" || s.Role == "merge":
		return "" // runs inside foremand, no process of its own
	case s.Alive:
		return fmt.Sprintf("  pid %d 存活", s.Pid)
	case s.Pid > 0:
		return fmt.Sprintf("  pid %d 已不存在  [运行中但没有进程]", s.Pid)
	}
	return "  [运行中但没有进程]"
}

// lastModelText names the models the latest ended Run really used (D-586);
// nothing for a Run recorded without them.
func lastModelText(r server.Req) string {
	if len(r.LastModels) == 0 {
		return ""
	}
	return fmt.Sprintf("  上次 %s 实际模型 %s", r.LastRole, strings.Join(r.LastModels, "、"))
}
