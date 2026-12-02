package cikit

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Periods of the kit (D-192).
const (
	ReadEvery    = time.Hour          // how often the workflow files are read per project
	RemindEvery  = 24 * time.Hour     // the gap reminder while gaps exist
	DriftWindow  = 7 * 24 * time.Hour // a job with an l0 failing first CI twice inside this is drift
	DriftFailing = 2
)

// Kit holds the state of the reminders and first-run observations in global.db.
type Kit struct {
	DB    *sqlite.DB
	Clock clock.Clock
	// Notify sends one message to the owner.
	Notify func(ctx context.Context, text string) error
	// Quiet reports quiet hours: reminders and inventory changes wait.
	Quiet func() bool
}

// Source is one project as the kit sees it.
type Source struct {
	Project  string
	Cfg      schema.Project
	Profiles []model.Profile
	// Workflows reads .github/workflows of the default branch (the mirror).
	Workflows func(ctx context.Context) (map[string]string, error)
}

// report reads and compares; readErr is a failure to read the files (retry
// later), parseErr a workflow file that did not parse (told once).
func (k *Kit) report(ctx context.Context, s Source) (rep Report, parseErr, readErr error) {
	files, err := s.Workflows(ctx)
	if err != nil {
		return Report{}, nil, err
	}
	jobs, perr := ParseAll(files)
	return Compare(jobs, s.Cfg, s.Profiles, k.Clock.Now()), perr, nil
}

// Check is what onboarding item OB-19 and the status line use: the detail
// text and the number of gaps. A parse failure is an error (reported, never a
// block).
func (k *Kit) Check(ctx context.Context, s Source) (string, int, error) {
	r, perr, err := k.report(ctx, s)
	if err == nil {
		err = perr
	}
	if err != nil {
		return "", 0, err
	}
	return r.Detail(), r.Count(), nil
}

type kitRow struct {
	checked, reminded time.Time
	inventory         string
	parseErr          string
	found             bool
}

func (k *Kit) load(ctx context.Context, project string) (kitRow, error) {
	var r kitRow
	err := k.DB.Read(ctx, func(tx *sql.Tx) error {
		var c, rem string
		e := tx.QueryRowContext(ctx, `SELECT checked_at, inventory, reminded_at, parse_err FROM ci_kit WHERE project = ?`, project).Scan(&c, &r.inventory, &rem, &r.parseErr)
		if e == sql.ErrNoRows {
			return nil
		}
		if e != nil {
			return e
		}
		r.found = true
		r.checked, _ = time.Parse(time.RFC3339, c)
		r.reminded, _ = time.Parse(time.RFC3339, rem)
		return nil
	})
	return r, err
}

func (k *Kit) save(ctx context.Context, project string, r kitRow) error {
	f := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	return k.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO ci_kit(project, checked_at, inventory, reminded_at, parse_err) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(project) DO UPDATE SET checked_at = excluded.checked_at, inventory = excluded.inventory, reminded_at = excluded.reminded_at, parse_err = excluded.parse_err`,
			project, f(r.checked), r.inventory, f(r.reminded), r.parseErr)
		return err
	})
}

// Tick reads the workflow files of a running project at most once per
// ReadEvery and tells the owner: a parse failure once per distinct error, a
// change of the inventory (a check appeared or went away; the first reading is
// silent), and each RemindEvery while gaps exist. Quiet hours postpone all of
// it. It never blocks anything.
func (k *Kit) Tick(ctx context.Context, s Source) error {
	now := k.Clock.Now()
	row, err := k.load(ctx, s.Project)
	if err != nil {
		return err
	}
	if row.found && now.Sub(row.checked) < ReadEvery {
		return nil
	}
	if k.Quiet != nil && k.Quiet() {
		return nil
	}
	rep, perr, err := k.report(ctx, s)
	if err != nil {
		return err // not read: nothing saved, the next tick retries
	}
	next := row
	next.found, next.checked = true, now
	var sendErr error
	if perr != nil {
		if perr.Error() != row.parseErr {
			msg := fmt.Sprintf("项目 %s：读不懂默认分支的 CI workflow 文件，CI 覆盖检查暂停（只通知，不阻断）：%s", s.Project, trunc(perr.Error(), 300))
			sendErr = k.Notify(ctx, msg) // told once even when the send fails
		}
		next.parseErr = perr.Error()
		if err := k.save(context.WithoutCancel(ctx), s.Project, next); err != nil {
			return err
		}
		return sendErr
	}
	next.parseErr = ""
	keys := Keys(rep.Jobs)
	sort.Strings(keys)
	next.inventory = strings.Join(keys, "\n")
	if row.found && next.inventory != row.inventory {
		added, removed := diff(strings.Fields(row.inventory), keys)
		msg := fmt.Sprintf("项目 %s：默认分支的 CI 检查清单有变化。新增：%s；移除：%s。", s.Project, listOr(added), listOr(removed))
		if rep.Count() > 0 {
			msg += fmt.Sprintf("\n现在有 %d 处检查没有本地 L0，见下一条每日提醒或 foreman status。", rep.Count())
		}
		if err := k.Notify(ctx, msg); err != nil {
			sendErr = err // the new inventory is still saved: no retry loop
		}
	}
	if rep.Count() > 0 && (next.reminded.IsZero() || now.Sub(next.reminded) >= RemindEvery) {
		// A failed send counts as attempted today: a message Telegram refuses
		// (too long, bad request) must not be retried every tick.
		next.reminded = now
		if err := k.Notify(ctx, rep.Summary(s.Project)); err != nil {
			sendErr = err
		}
	}
	// Saved even when the loop's time limit (D-202) ended the send: a message
	// that went out must not be sent again on the next tick (D-198).
	if err := k.save(context.WithoutCancel(ctx), s.Project, next); err != nil {
		return err
	}
	return sendErr
}

func diff(old, cur []string) (added, removed []string) {
	in := func(set []string, x string) bool {
		for _, s := range set {
			if s == x {
				return true
			}
		}
		return false
	}
	for _, c := range cur {
		if !in(old, c) {
			added = append(added, c)
		}
	}
	for _, o := range old {
		if !in(cur, o) {
			removed = append(removed, o)
		}
	}
	return
}

func listOr(l []string) string {
	if len(l) == 0 {
		return "无"
	}
	return strings.Join(l, "、")
}

func trunc(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}
