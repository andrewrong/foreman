package schema

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// CIGaps is the status line for a project that has no [[ci]] at all: its CI
// coverage is unknown (D-192). Uncovered rows are listed once, by onboarding
// item OB-19 (internal/pipeline/cikit), not here.
func CIGaps(projects map[string]Project) []string {
	names := make([]string, 0, len(projects))
	for n, p := range projects {
		if !p.TrackingOnly && len(p.CI) == 0 {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	out := make([]string, len(names))
	for i, n := range names {
		out[i] = fmt.Sprintf("项目 %s：CI 覆盖未启用（没有 [[ci]]，CI 检查是否有本地 L0 未知）", n)
	}
	return out
}

// RowCovered reports whether a [[ci]] row is covered at now. A waive without
// waive_until holds until the owner removes it (an owner decision is not a
// monthly chore); one with waive_until holds through that day.
func RowCovered(c CICheck, have map[string]bool, now time.Time) bool {
	switch {
	case len(c.L0) > 0:
		return true
	case c.Waive != "":
		return waiveLive(c.WaiveUntil, now)
	case len(c.SameAs) > 0:
		return have[strings.Join(c.SameAs, "\x00")]
	}
	return false
}

func waiveLive(until string, now time.Time) bool {
	if until == "" {
		return true
	}
	d, err := time.Parse(time.DateOnly, until)
	if err != nil {
		return false
	}
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	return !d.Before(today)
}

// L0Set is the set of language L0 commands in force for p: the project's
// override of a language replaces that language's profile commands.
func L0Set(p Project, profiles []model.Profile) map[string]bool {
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
