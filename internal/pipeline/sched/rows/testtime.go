package rows

// D-695: what the stored command times (runs.cmd_times, D-541) say about the
// cost of a project's tests. Both signals only inform; neither touches a
// requirement's state. Machine load makes wall times noisy, hence a ratio with
// a minimum difference over a median, and several runs in a row.

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const (
	slowFactor     = 2                // latest run at least this multiple of the median
	slowMinExtraMS = 30_000           // and at least this much over it
	slowMinSamples = 5                // fewer passing runs give no median
	slowSamples    = 20               // "recent"
	nearLimitRuns  = 3                // consecutive runs over half of l0_budget.timeout
	noteQuiet      = 7 * 24 * 60 * 60 // seconds before a handled note may come back
)

type checkRun struct {
	req, outcome string
	cmds         model.CmdRecord
}

// checkRuns visits the ended check Runs of a project that stored command
// times, newest first, until more returns false.
func checkRuns(ctx context.Context, tx *sql.Tx, project string, more func(checkRun) bool) error {
	rs, err := tx.QueryContext(ctx, `SELECT req_id, COALESCE(outcome, ''), cmd_times FROM runs
		WHERE role = 'check' AND status = 'ended' AND cmd_times IS NOT NULL AND req_id LIKE 'R-' || ? || '-%'
		ORDER BY LENGTH(id) DESC, id DESC`, project)
	if err != nil {
		return err
	}
	defer rs.Close()
	for rs.Next() {
		var c checkRun
		var raw string
		if err := rs.Scan(&c.req, &c.outcome, &raw); err != nil {
			return err
		}
		if model.ProjectOf(c.req) != project { // "R-a-%" also matches project a-b
			continue
		}
		c.cmds = model.ParseCmdRecord(raw)
		if !more(c) {
			break
		}
	}
	return rs.Err()
}

func l0TestMS(r model.CmdRecord) (ms int64) {
	for _, t := range r.Totals {
		if t.Phase == model.PhaseL0 && t.Kind == model.KindTest {
			ms += t.WallMS
		}
	}
	return ms
}

// SlowTest is the context.md notice for a requirement whose latest checked L0
// tests took much longer than the median of the other requirements' recent
// passing checks; "" when there is nothing to say.
func SlowTest(ctx context.Context, tx *sql.Tx, reqID string) (string, error) {
	var latest int64
	var others []int64
	err := checkRuns(ctx, tx, model.ProjectOf(reqID), func(c checkRun) bool {
		switch ms := l0TestMS(c.cmds); {
		case ms == 0:
		case c.req == reqID:
			if latest == 0 {
				latest = ms
			}
		case c.outcome == "ok" && len(others) < slowSamples:
			others = append(others, ms)
		}
		return latest == 0 || len(others) < slowSamples
	})
	if err != nil || len(others) < slowMinSamples {
		return "", err
	}
	slices.Sort(others)
	median := (others[(len(others)-1)/2] + others[len(others)/2]) / 2
	if latest < slowFactor*median || latest-median < slowMinExtraMS {
		return "", nil
	}
	return fmt.Sprintf("The L0 test commands of this requirement's latest check took %ds; the recent median of this project is %ds (%d passing checks of other requirements). "+
		"Machine load makes times noisy and this alone fails nothing. If this change added the cost, make its tests cheaper; a reviewer reports that as a minor finding.",
		latest/1000, median/1000, len(others)), nil
}

// NoteNearTimeout leaves one main-window note for a project whose test command
// used more than half of l0_budget.timeout in the last three checks, long
// before it times out. No second note while one is open or within noteQuiet.
func NoteNearTimeout(ctx context.Context, tx *sql.Tx, project string, now time.Time) error {
	var seen int
	var last model.CmdTime
	near := true
	err := checkRuns(ctx, tx, project, func(c checkRun) bool {
		var worst model.CmdTime
		for _, cmd := range c.cmds.Cmds {
			if cmd.Phase == model.PhaseL0 && cmd.Kind == model.KindTest && cmd.LimitMS > 0 && cmd.DurMS >= worst.DurMS {
				worst = cmd
			}
		}
		if worst.LimitMS == 0 {
			return true
		}
		if seen == 0 {
			last = worst
		}
		seen++
		near = near && 2*worst.DurMS > worst.LimitMS
		return near && seen < nearLimitRuns
	})
	if err != nil || !near || seen < nearLimitRuns {
		return err
	}
	text := fmt.Sprintf("测试耗时提醒：项目 %s 的测试命令连续 %d 次检查超过 l0_budget.timeout 的一半（最近一次 %ds，上限 %ds：%s）。超时后需求无法通过检查；请尽早安排缩短测试（进程内调用、少起子进程、共享夹具）。",
		project, nearLimitRuns, last.DurMS/1000, last.LimitMS/1000, last.Label)
	from := "test-time:" + project
	_, err = tx.ExecContext(ctx, `INSERT INTO main_notes (ts, from_window, text) SELECT ?1, ?2, ?3
		WHERE NOT EXISTS (SELECT 1 FROM main_notes WHERE from_window = ?2 AND (status = 'open' OR ts > ?4))`,
		now.UTC().Format(TimeLayout), from, text, now.Add(-noteQuiet*time.Second).UTC().Format(TimeLayout))
	return err
}
