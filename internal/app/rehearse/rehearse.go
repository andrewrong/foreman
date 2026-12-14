// Package rehearse runs an onboarding rehearsal (D-425): every stage foreman
// will run against a project's real base branch, in a scratch checkout, with
// no effect on live state. The CLI and the daemon share it.
package rehearse

import (
	"fmt"
	"strings"
)

// Stage names, in report order.
const (
	StagePrepare = "环境准备与 L0"
	StageDryRun  = "基线演练"
	StageTree    = "隐私全树扫描"
	StageCI      = "CI 检查"
	StageKeeper  = "keeper 构建"
)

// Class says whose change fixes a failed step.
type Class string

const (
	ClassForeman Class = "foreman 缺陷"
	ClassProject Class = "项目侧改动"
)

// Step is the outcome of one check inside a stage.
type Step struct {
	Stage  string
	Name   string
	OK     bool
	Detail string
	Class  Class
}

// Report is the whole rehearsal of one project.
type Report struct {
	Project string
	Steps   []Step
}

// Passed reports whether every step passed (an empty report did not run).
func (r Report) Passed() bool {
	if len(r.Steps) == 0 {
		return false
	}
	for _, s := range r.Steps {
		if !s.OK {
			return false
		}
	}
	return true
}

// Text is the owner-facing Chinese report, conclusion first.
func (r Report) Text() string {
	var b strings.Builder
	bad := 0
	for _, s := range r.Steps {
		if !s.OK {
			bad++
		}
	}
	switch {
	case len(r.Steps) == 0:
		fmt.Fprintf(&b, "项目 %s 的接入演练未运行任何步骤，视为未通过。\n", r.Project)
	case bad == 0:
		fmt.Fprintf(&b, "项目 %s 的接入演练通过（%d 步全部通过）。\n", r.Project, len(r.Steps))
	default:
		fmt.Fprintf(&b, "项目 %s 的接入演练未通过：%d/%d 步失败。\n", r.Project, bad, len(r.Steps))
	}
	for _, s := range r.Steps {
		mark := "通过"
		if !s.OK {
			mark = "失败"
		}
		line := fmt.Sprintf("- [%s] %s", mark, s.Stage)
		if s.Name != "" {
			line += "：" + s.Name
		}
		if !s.OK {
			c := s.Class
			if c == "" {
				c = ClassProject
			}
			line += "（" + string(c) + "）"
		}
		b.WriteString(line + "\n")
		if !s.OK && s.Detail != "" {
			for _, l := range strings.Split(strings.TrimSpace(s.Detail), "\n") {
				b.WriteString("    " + l + "\n")
			}
		}
	}
	return b.String()
}

// CIStage judges the base head's CI state (green, pending, failed, none) and
// the OB-20 findings. A forge error is foreman's, a not-green project is the
// project's.
func CIStage(state string, err error, findings []string) Step {
	st := Step{Stage: StageCI, Name: "默认分支 CI 与 workflow 配置"}
	switch {
	case err != nil:
		st.Detail, st.Class = "无法读取 CI 状态："+err.Error(), ClassForeman
	case state != "green":
		st.Detail, st.Class = "默认分支最新提交的 CI 状态是 "+state+"，需要 green", ClassProject
	case len(findings) > 0:
		st.Detail, st.Class = strings.Join(findings, "\n"), ClassProject
	default:
		st.OK = true
	}
	return st
}
