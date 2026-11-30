package schema

import (
	"fmt"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// CIGaps compares the CI checks each project declares ([[ci]], D-167) with
// what L0 runs, and returns one Chinese status line per project that has a
// check L0 does not cover. A check is covered when foreman runs its own l0
// command, when its same_as command is one the language L0 runs, or when the
// owner waived it with a reason. Projects declaring no [[ci]] are not listed.
func CIGaps(projects map[string]Project, profiles []model.Profile) []string {
	names := make([]string, 0, len(projects))
	for n := range projects {
		names = append(names, n)
	}
	sort.Strings(names)
	var out []string
	for _, n := range names {
		p := projects[n]
		if p.TrackingOnly {
			continue
		}
		var gaps []string
		have := l0Commands(p, profiles)
		for _, c := range p.CI {
			if !ciCovered(c, have) {
				gaps = append(gaps, c.Name)
			}
		}
		if len(gaps) > 0 {
			out = append(out, fmt.Sprintf("项目 %s：CI 检查 L0 未覆盖，只在 CI 才会发现：%s（在 [[ci]] 里给出 l0 命令或 waive 原因）", n, strings.Join(gaps, "、")))
		}
	}
	return out
}

func ciCovered(c CICheck, have map[string]bool) bool {
	switch {
	case len(c.L0) > 0, c.Waive != "":
		return true
	case len(c.SameAs) > 0:
		return have[strings.Join(c.SameAs, "\x00")]
	}
	return false
}

// l0Commands is the set of language L0 commands in force for p: the project's
// override of a language replaces that language's profile commands.
func l0Commands(p Project, profiles []model.Profile) map[string]bool {
	have := map[string]bool{}
	add := func(set [][]string) {
		for _, argv := range set {
			have[strings.Join(argv, "\x00")] = true
		}
	}
	ov := ProfileOverrides(p)
	for _, pr := range profiles {
		o := ov[pr.Lang]
		if o.L0 != nil {
			add(*o.L0)
		} else {
			add(pr.L0)
		}
		if o.Full != nil {
			add(*o.Full)
		} else {
			add(pr.Full)
		}
	}
	return have
}
