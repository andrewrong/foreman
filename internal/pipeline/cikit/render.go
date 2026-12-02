package cikit

import (
	"fmt"
	"strconv"
	"strings"
)

// NotRun is said wherever a candidate command is shown (OB-13, D-192): the
// candidates come from reading the workflow files only.
const NotRun = "候选命令只是从 workflow 文件里读出来的，foreman 不会直接运行它们。你把它们贴进项目 toml 的 [[ci]] l0 之后，再执行 foreman onboard <项目>：接入检查 OB-13 会在沙箱里用同样的命令原样试跑（用真实的沙箱启动器），失败时报告里会写出失败的命令；之后每个步骤的 check L0 也会运行它们。"

// Detail is the text of onboarding item OB-19 and of the daily reminder: every
// gap, then a pasteable [[ci]] candidate for each gap that has one.
func (r Report) Detail() string {
	var b strings.Builder
	if r.Count() == 0 {
		return "CI 检查都有本地 L0 覆盖"
	}
	if len(r.Gaps) == 0 { // no [[ci]] and nothing to list
		return "项目没有 [[ci]]，workflow 文件里也列不出检查；至少写一行 [[ci]]（l0、same_as 或带理由的 waive）说明 CI 检查怎么处理"
	}
	if r.NoRows {
		b.WriteString("项目没有 [[ci]]；")
	}
	fmt.Fprintf(&b, "CI 里有 %d 处检查没有本地 L0（l0、same_as 或 waive）：\n", r.Count())
	for _, g := range r.Gaps {
		fmt.Fprintf(&b, "  - %s 的 job %s", g.Job.File, g.Job.ID)
		if g.Job.Name != g.Job.ID {
			fmt.Fprintf(&b, "（%s）", g.Job.Name)
		}
		switch {
		case g.Job.Reusable:
			b.WriteString("：调用可复用 workflow，不展开，整体写一行")
		case len(g.Steps) > 0:
			labels := make([]string, len(g.Steps))
			for i, s := range g.Steps {
				labels[i] = s.Label()
			}
			b.WriteString("：步骤 " + strings.Join(labels, "、"))
		}
		for _, n := range g.Job.Notes {
			b.WriteString("；" + n)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n可以贴进项目 toml 的 [[ci]]：\n")
	b.WriteString(r.Snippets())
	b.WriteString("\n" + NotRun)
	if len(r.Unknown) > 0 {
		b.WriteString("\n另有 [[ci]] 行在 workflow 文件里找不到对应检查（不猜）：" + strings.Join(r.Unknown, "、"))
	}
	return b.String()
}

// Snippets is the [[ci]] text for every gap.
func (r Report) Snippets() string {
	var parts []string
	for _, g := range r.Gaps {
		head := func(name, step string) string {
			s := fmt.Sprintf("[[ci]]\nname = %q\nworkflow = %q\njob = %q\n", name, g.Job.File, g.Job.ID)
			if step != "" {
				s += fmt.Sprintf("step = %q\n", step)
			}
			return s
		}
		tail := "# l0 = [...]   or   waive = \"reason\"   (waive_until = \"YYYY-MM-DD\" is optional)\n"
		switch {
		case len(g.Steps) == 1 && len(g.Job.Steps) == 1:
			s := head(g.Job.Name, "")
			if c := g.Steps[0].Candidate; c != nil {
				s += "l0 = " + argv(c) + "\n"
			} else {
				s += tail
			}
			parts = append(parts, s)
		case len(g.Steps) == 0:
			parts = append(parts, head(g.Job.Name, "")+tail)
		default:
			for _, st := range g.Steps {
				s := head(g.Job.Name+" / "+st.Label(), st.Label())
				if st.Candidate != nil {
					s += "l0 = " + argv(st.Candidate) + "\n"
				} else {
					s += tail
				}
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

func argv(a []string) string {
	q := make([]string, len(a))
	for i, s := range a {
		q[i] = strconv.Quote(s)
	}
	return "[" + strings.Join(q, ", ") + "]"
}

// maxSummaryJobs bounds how many jobs the short reminder names.
const maxSummaryJobs = 8

// Summary is the short owner message of the daily reminder: the number of
// gaps and which workflow/job, at most maxSummaryJobs of them with a "…还有 N
// 处" tail, and where the full list with the [[ci]] snippets is printed. It
// stays far below Telegram's 4096-character limit however many gaps exist.
func (r Report) Summary(project string) string {
	total := r.Count()
	var b strings.Builder
	fmt.Fprintf(&b, "项目 %s 的 CI 检查还有 %d 处缺口（每天提醒一次，不影响接需求）：", project, total)
	shown := 0
	for _, g := range r.Gaps {
		if shown >= maxSummaryJobs {
			break
		}
		n := max(1, len(g.Steps))
		fmt.Fprintf(&b, "\n  - %s 的 job %s", trunc(g.Job.File, 80), trunc(g.Job.ID, 80))
		shown += n
	}
	if rest := total - shown; rest > 0 && len(r.Gaps) > 0 {
		fmt.Fprintf(&b, "\n  …还有 %d 处", rest)
	}
	fmt.Fprintf(&b, "\n完整清单和可贴进 toml 的 [[ci]]：在服务器上运行 foreman onboard %s（看 OB-19）", project)
	return b.String()
}
