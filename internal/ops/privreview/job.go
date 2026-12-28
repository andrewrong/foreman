// Package privreview is the daily privacy review of the public repositories
// registered in privguard (D-660). It only reminds: nothing waits for it.
package privreview

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	metaKey      = "privacy.review"
	maxAttempts  = 3
	retryAfter   = time.Hour
	attemptLimit = time.Hour // privguard: at most 10 calls of 5 minutes each
)

// state is the last day's review, kept in global.db so that a restart neither
// runs a day twice nor forgets what an earlier attempt found.
type state struct {
	Day      string    `json:"day"`
	Last     time.Time `json:"last"`
	Next     time.Time `json:"next"`
	Attempts int       `json:"attempts"`
	Done     bool      `json:"done"`
	Repos    []string  `json:"repos"`
	Pending  []string  `json:"pending"`
	Findings []string  `json:"findings"`
	Unread   []string  `json:"unread"`
	Failed   []string  `json:"failed"`
	CostUSD  float64   `json:"cost_usd"`
}

// Daily runs the review off the caller's goroutine, one run at a time.
type Daily struct {
	on, busy atomic.Bool
}

// Tick starts the day's review, or its next attempt, when it is due. It is off
// without a program. home is FOREMAN_HOME and note leaves a note for the owner.
func (d *Daily) Tick(ctx context.Context, cfg schema.PrivacyReview, home string, db *sqlite.DB, clk clock.Clock, wg *sync.WaitGroup, note func(context.Context, string) error) {
	d.on.Store(cfg.Program != "")
	if cfg.Program == "" || !d.busy.CompareAndSwap(false, true) {
		return
	}
	now := clk.Now()
	st, err := load(ctx, db)
	open := st.Day != "" && !st.Done
	due := open && !now.Before(st.Next) ||
		!open && st.Day != now.Format(time.DateOnly) && now.Format("15:04") >= cfg.At
	if err != nil || !due {
		d.busy.Store(false)
		return
	}
	if !open {
		st = state{Day: now.Format(time.DateOnly)}
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer d.busy.Store(false)
		attempt(ctx, runner{cfg: cfg, home: home}, st, now, db, note)
	}()
}

// attempt reviews the pending repositories once. The attempt is recorded before
// it starts, so a daemon stopped in the middle does not repeat it at once.
func attempt(ctx context.Context, r runner, st state, now time.Time, db *sqlite.DB, note func(context.Context, string) error) {
	st.Attempts, st.Last, st.Next = st.Attempts+1, now, now.Add(retryAfter)
	repos, err := r.repos()
	if err != nil {
		st.Failed, st.Pending = append(st.Failed, err.Error()), nil
	}
	if st.Attempts == 1 {
		for _, p := range repos {
			st.Repos = append(st.Repos, p.Name)
		}
		st.Pending = st.Repos
	}
	if save(ctx, db, st) != nil {
		return
	}
	run, cancel := context.WithTimeout(ctx, attemptLimit) // real-clock: bounds a real subprocess
	defer cancel()
	var again, reasons []string
	for _, p := range repos {
		if !slices.Contains(st.Pending, p.Name) {
			continue
		}
		res := r.review(run, p)
		st.CostUSD += res.cost
		st.Findings = union(st.Findings, res.findings)
		st.Unread = union(st.Unread, res.unread)
		switch {
		case res.retry:
			again, reasons = append(again, p.Name), append(reasons, p.Name+"："+res.failure)
		case res.failure != "":
			st.Failed = append(st.Failed, p.Name+"："+res.failure)
		}
	}
	if ctx.Err() != nil { // the daemon is stopping: what it killed did not fail
		return
	}
	st.Pending = again
	if st.Done = len(again) == 0 || st.Attempts >= maxAttempts; st.Done {
		st.Failed, st.Pending = append(st.Failed, reasons...), nil
		if text := st.note(); text != "" {
			if err := note(ctx, text); err != nil {
				st.Failed = append(st.Failed, "提醒未写入："+err.Error())
			}
		}
	}
	_ = save(ctx, db, st)
}

func union(a, b []string) []string {
	for _, s := range b {
		if !slices.Contains(a, s) {
			a = append(a, s)
		}
	}
	return a
}

// note is what the owner is told, "" for a clean day: places and categories
// only, never the matched text.
func (st state) note() string {
	var b strings.Builder
	for _, s := range []struct {
		title string
		lines []string
	}{{"失败", st.Failed}, {"发现", st.Findings}, {"未读全，请自己看", st.Unread}} {
		if len(s.lines) > 0 {
			fmt.Fprintf(&b, "\n%s %d 处：\n- %s", s.title, len(s.lines), strings.Join(s.lines, "\n- "))
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "隐私复查 " + st.Day + "（只提醒，不挡推送）" + b.String()
}

// Lines is the status line of the review; none while it is off.
func (d *Daily) Lines(db *sqlite.DB) []string {
	if !d.on.Load() {
		return nil
	}
	st, err := load(context.Background(), db)
	switch {
	case err != nil:
		return []string{"记录读取失败：" + err.Error()}
	case st.Day == "":
		return []string{"尚未运行"}
	}
	verdict := "完成"
	switch {
	case !st.Done:
		verdict = fmt.Sprintf("未完成（第 %d/%d 次），将重试", st.Attempts, maxAttempts)
	case len(st.Failed) > 0:
		verdict = "失败"
	case len(st.Unread) > 0:
		verdict = "未读全"
	}
	line := fmt.Sprintf("%s %s，仓库 %s，发现 %d 处，费用 $%.2f", st.Last.Format("2006-01-02 15:04"), verdict, strings.Join(st.Repos, "、"), len(st.Findings), st.CostUSD)
	if len(st.Unread) > 0 {
		line += fmt.Sprintf("，%d 处未读全", len(st.Unread))
	}
	if len(st.Failed) > 0 {
		line += "；" + strings.Join(st.Failed, "；")
	}
	return []string{line}
}

func load(ctx context.Context, db *sqlite.DB) (state, error) {
	var v string
	err := db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, metaKey).Scan(&v)
	})
	var st state
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal([]byte(v), &st)
}

func save(ctx context.Context, db *sqlite.DB, st state) error {
	v, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key,value) VALUES (?,?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, metaKey, string(v))
		return err
	})
}
