package schema

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// MaxWaiveDays is how far ahead a waive_until may lie (D-192).
const MaxWaiveDays = 30

// CIGaps compares the CI checks each project declares ([[ci]], D-167) with
// what L0 runs, and returns Chinese status lines. A check is covered when
// foreman runs its own l0 command, when its same_as command is one the
// language L0 runs, or when the owner waived it with a reason that has not
// expired. A project without any [[ci]] is reported as "not enabled" (D-192);
// a waive without an expiry keeps working and is reported as "no-expiry".
// now is the date the waive expiry is judged against.
func CIGaps(projects map[string]Project, profiles []model.Profile, now time.Time) []string {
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
		if len(p.CI) == 0 {
			out = append(out, fmt.Sprintf("项目 %s：CI 覆盖未启用（没有 [[ci]]，CI 检查是否有本地 L0 未知）", n))
			continue
		}
		var gaps, open []string
		have := L0Set(p, profiles)
		for _, c := range p.CI {
			if !RowCovered(c, have, now) {
				gaps = append(gaps, c.Name)
			}
			if c.Waive != "" && c.WaiveUntil == "" {
				open = append(open, c.Name)
			}
		}
		if len(gaps) > 0 {
			out = append(out, fmt.Sprintf("项目 %s：CI 检查 L0 未覆盖，只在 CI 才会发现：%s（在 [[ci]] 里给出 l0 命令，或写 waive 原因与 30 天内的 waive_until）", n, strings.Join(gaps, "、")))
		}
		if len(open) > 0 {
			out = append(out, fmt.Sprintf("项目 %s：waive 没有到期日（no-expiry）：%s（建议补 waive_until）", n, strings.Join(open, "、")))
		}
	}
	return out
}

// RowCovered reports whether a [[ci]] row is covered at now. A waive counts
// while its waive_until is today or later and at most MaxWaiveDays ahead; one
// without waive_until is an older waive and keeps counting.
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
	return !d.Before(today) && !d.After(today.AddDate(0, 0, MaxWaiveDays))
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
