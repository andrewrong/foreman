package validate

import (
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// The split criteria of D-223 8 that a draft's own fields decide. The
// messages are the owner's (Chinese): each unmet criterion with its measured
// number, so the owner can split the requirement from the message alone.
const (
	// MaxAcceptance is the most acceptance items one requirement carries (b).
	MaxAcceptance = 8
	// MaxLayers is the most layers one requirement touches (c).
	MaxLayers = 2
	// MaxEstLines is the estimate above which a draft is rejected (f).
	MaxEstLines = 800
	// LargeEstLines is where an estimate starts to be recorded as large:
	// accepted, advisory only.
	LargeEstLines = 400
)

// What a size rejection tells the drafter to do (D-630): a plain draft can
// become several requirements or a bundle, a bundle part only more parts.
const (
	splitDraft = "拆成多个需求（或用 parts 打成一个包）"
	splitPart  = "把这个部分拆成同一个包里的更多部分"
)

func kinds() []string { return []string{"behavior", "refactor", "migration"} }

// splitProblems checks criteria b to f and the executability of every
// acceptance item. Criteria a and g cannot be decided mechanically; the
// drafter owns them and the reviewer sees them.
func splitProblems(d model.Draft, split string) []string {
	var p []string
	if n := len(d.Spec.Outcome); n > MaxAcceptance {
		p = append(p, fmt.Sprintf("验收项 %d > %d（拆分准则 b）：请%s，每个不超过 %d 条", n, MaxAcceptance, split, MaxAcceptance))
	}
	layers := distinct(d.Layers)
	switch {
	case len(layers) == 0:
		p = append(p, "层数未声明（拆分准则 c）：layers 须列出触及的层（数据模型 / 计算 / API / 页面），至少 1 个")
	case len(layers) > MaxLayers:
		p = append(p, fmt.Sprintf("层数 %d > %d（拆分准则 c）：触及 %s；请按层%s", len(layers), MaxLayers, strings.Join(layers, "、"), split))
	}
	if !slices.Contains(kinds(), d.Kind) {
		p = append(p, fmt.Sprintf("kind %q 不是单一取值（拆分准则 d、e）：须为 %s 之一；重构、迁移与新行为不得混在一个需求里", d.Kind, strings.Join(kinds(), "、")))
	}
	switch {
	case d.EstLines <= 0:
		p = append(p, fmt.Sprintf("估计行数 %d 无效（拆分准则 f）：est_lines 须为正整数", d.EstLines))
	case d.EstLines > MaxEstLines:
		p = append(p, fmt.Sprintf("估计行数 %d > %d（拆分准则 f）：请%s后重新提交，不会自动拆分", d.EstLines, MaxEstLines, split))
	}
	for _, a := range d.Spec.Outcome {
		if !executable(a) {
			p = append(p, fmt.Sprintf("验收项 %s 不可执行：verify=test 或 command 须在 verify_detail 给出要运行的测试或命令；只能靠阅读判断的项须标 verify=reading（由 reviewer 判断）", a.ID))
		}
	}
	return p
}

// executable: the item names something to run (test, command) or is marked as
// the reviewer's to read (verify=reading is the E-ACC name of verify=reviewer
// in D-223 9). Anything else, or an empty detail, cannot be checked.
func executable(a model.Acceptance) bool {
	if strings.TrimSpace(a.VerifyDetail) == "" {
		return false
	}
	switch a.Verify {
	case model.VerifyTest, model.VerifyCommand, model.VerifyReading, model.VerifyCI:
		return true
	}
	return false
}

func distinct(in []string) []string {
	var out []string
	for _, s := range in {
		if s = strings.TrimSpace(s); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out
}
