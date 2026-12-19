package toolwire

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/app/toolmise"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/toolver"
)

// Views is what `foreman tools` and `foreman status` show of the table, and the
// one write the owner may make by hand. Texts are for the owner, so Chinese.
type Views struct {
	Store    *toolver.Store
	Projects func() []string // the served projects
	Watch    interface{ Status() toolmise.Status }
	Runner   *Runner
	Clock    clock.Clock
}

const timeLayout = "2006-01-02 15:04"

// List is the table and each project's follow state.
func (v *Views) List() (string, error) {
	rows, err := v.Store.List()
	if err != nil {
		return "", err
	}
	have := map[string]toolver.Row{}
	for _, r := range rows {
		have[r.Tool] = r
	}
	var b strings.Builder
	b.WriteString("工具版本（统一版本表）\n")
	for _, tool := range toolver.Tools() {
		r, ok := have[tool]
		if !ok {
			fmt.Fprintf(&b, "  %-14s 未设置\n", tool)
			continue
		}
		prev := "无"
		if r.Prev != "" {
			prev = r.Prev
		}
		fmt.Fprintf(&b, "  %-14s %-10s 上一版 %-10s 记录于 %s\n", tool, r.Version, prev, r.Seen.Format(timeLayout))
	}
	b.WriteString("项目是否跟随\n")
	for _, p := range v.Projects() {
		follow, decided, err := v.Store.Following(p)
		if err != nil {
			return "", err
		}
		state := "未决定"
		switch {
		case decided && follow:
			state = "跟随"
		case decided:
			state = "不跟随"
		}
		fmt.Fprintf(&b, "  %-20s %s\n", p, state)
	}
	return b.String(), nil
}

// Set writes the table by hand. Detection moves the table only to a newer
// release (D-536), so a value set here is replaced by the next newer release and
// is never lowered by detection.
func (v *Views) Set(tool, version string) (string, error) {
	if !slices.Contains(toolver.Tools(), tool) {
		return "", fmt.Errorf("未知工具 %q；可用：%s", tool, strings.Join(toolver.Tools(), ", "))
	}
	before, err := v.Store.Get(tool)
	if err != nil {
		return "", err
	}
	if err := v.Store.Set(tool, version); err != nil {
		return "", fmt.Errorf("版本号 %q 不合法（字母数字开头，只含字母数字和 . _ + -）", version)
	}
	if before == "" {
		before = "未设置"
	}
	return fmt.Sprintf("%s 已设为 %s（原 %s）；检测到更新的发布版时会取代它，检测不会把它调低", tool, version, before), nil
}

// Command is the daemon's /v1/tools: op is "list" or "set".
func (v *Views) Command(_ context.Context, op, tool, version string) (string, error) {
	switch op {
	case "", "list":
		return v.List()
	case "set":
		return v.Set(tool, version)
	}
	return "", fmt.Errorf("未知操作 %q（list 或 set）", op)
}

// StatusLine is the one line of foreman status.
func (v *Views) StatusLine() string {
	n := 0
	if rows, err := v.Store.List(); err == nil {
		n = len(rows)
	}
	st := v.Watch.Status()
	checked := "从未"
	if !st.CheckedAt.IsZero() {
		checked = st.CheckedAt.Format(timeLayout)
	}
	fails := append(slices.Clone(st.Failing), v.Runner.Failures()...)
	tail := "无失败"
	if len(fails) > 0 {
		tail = "失败：" + strings.Join(fails, "；")
	}
	return fmt.Sprintf("工具版本：已设 %d/%d 项，上次检测 %s，%s", n, len(toolver.Tools()), checked, tail)
}
