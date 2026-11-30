package turns

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// timeLayout is the layout of the time columns (the writers use the same).
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// maxContextBytes bounds the context.md read for one Run.
const maxContextBytes = 4 << 20

// topRuns is how many Runs the table lists.
const topRuns = 5

// Row is one Run with its classification.
type Row struct {
	ID, Req, Role string
	Started       time.Time
	*Report
}

// Collect classifies the Runs that started in [from, to) and whose stream is
// kept under streams (runs-ok/<run id>/stdout.log, with context.md beside it
// when D-162 kept one). skipped counts the Runs without a kept stream.
func Collect(ctx context.Context, work *sqlite.DB, streams string, from, to time.Time) (rows []Row, skipped int, err error) {
	type rec struct{ id, req, role, at string }
	var recs []rec
	err = work.Read(ctx, func(tx *sql.Tx) error {
		q, err := tx.QueryContext(ctx, `SELECT id, req_id, role, started_at FROM runs
			WHERE started_at >= ? AND started_at < ? ORDER BY started_at`, from.UTC().Format(timeLayout), to.UTC().Format(timeLayout))
		if err != nil {
			return err
		}
		defer q.Close()
		for q.Next() {
			var r rec
			if err := q.Scan(&r.id, &r.req, &r.role, &r.at); err != nil {
				return err
			}
			recs = append(recs, r)
		}
		return q.Err()
	})
	if err != nil {
		return nil, 0, fmt.Errorf("turns: reading runs: %w", err)
	}
	for _, r := range recs {
		rep, ok := analyzeKept(filepath.Join(streams, r.id), r.role)
		if !ok {
			skipped++
			continue
		}
		at, _ := time.Parse(timeLayout, r.at)
		rows = append(rows, Row{ID: r.id, Req: r.req, Role: r.role, Started: at, Report: rep})
	}
	return rows, skipped, nil
}

func analyzeKept(dir, role string) (*Report, bool) {
	f, err := os.Open(filepath.Join(dir, "stdout.log"))
	if err != nil {
		return nil, false
	}
	defer f.Close()
	opt := Options{StrictReads: role == "reviewer"}
	if c, err := os.Open(filepath.Join(dir, "context.md")); err == nil {
		b, _ := io.ReadAll(io.LimitReader(c, maxContextBytes))
		_ = c.Close()
		opt.Context = string(b)
	}
	rep, err := Analyze(f, opt)
	if err != nil || rep.Turns == 0 {
		return nil, false
	}
	return rep, true
}

// DigestFunc is the digest's hook (D-166): the lines about the Runs that
// started in [from, to), empty when there is nothing to say.
func DigestFunc(work *sqlite.DB, streams string) func(ctx context.Context, from, to time.Time) string {
	return func(ctx context.Context, from, to time.Time) string {
		rows, _, err := Collect(ctx, work, streams, from, to)
		if err != nil {
			return ""
		}
		return DigestText(rows)
	}
}

func byTurns(rows []Row) []Row {
	s := append([]Row(nil), rows...)
	sort.SliceStable(s, func(i, j int) bool { return s[i].Turns > s[j].Turns })
	return s
}

func kilo(n int64) string { return fmt.Sprintf("%dk", (n+500)/1000) }

// DigestText is the digest's two lines (D-166): the Run with most turns and
// the totals per class. Empty without Runs.
func DigestText(rows []Row) string {
	if len(rows) == 0 {
		return ""
	}
	top := byTurns(rows)[0]
	tot := totals(rows)
	var b strings.Builder
	fmt.Fprintf(&b, "  昨日最多轮：%s %s %d 轮（找上下文 %d，foreman 杂事 %d，环境 %d）\n", top.ID, top.Role, top.Turns,
		top.Stats[Context].Turns, top.Stats[Meta].Turns, top.Stats[Env].Turns)
	fmt.Fprintf(&b, "  昨日各类轮数（%d 个 Run）：工作 %d，找上下文 %d，foreman 杂事 %d，环境 %d；估计新写入缓存：找上下文 %s，foreman 杂事 %s，环境 %s\n",
		len(rows), tot[Work].Turns, tot[Context].Turns, tot[Meta].Turns, tot[Env].Turns,
		kilo(tot[Context].CacheWrite), kilo(tot[Meta].CacheWrite), kilo(tot[Env].CacheWrite))
	return b.String()
}

func totals(rows []Row) map[Class]Stat {
	tot := map[Class]Stat{}
	for _, r := range rows {
		for c, s := range r.Stats {
			t := tot[c]
			t.Turns += s.Turns
			t.CacheWrite += s.CacheWrite
			tot[c] = t
		}
	}
	return tot
}

// Table is the output of `foreman runs waste`: the Runs with most turns and
// the totals per role and per class (D-166).
func Table(rows []Row, skipped int, window string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "最近 %s 的轮数分析：%d 个 Run 有保留的事件流", window, len(rows))
	if skipped > 0 {
		fmt.Fprintf(&b, "，%d 个没有（未保留或已被清理）", skipped)
	}
	b.WriteString("\n注：缓存写入按工具结果大小分摊到产生它的调用，是估计值\n")
	if len(rows) == 0 {
		return b.String()
	}
	b.WriteString("\n轮数最多的 Run\n")
	w := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "Run\t角色\t需求\t轮数\t工作\t找上下文\tforeman 杂事\t环境\t首轮上下文\t新写入缓存\t费用")
	for i, r := range byTurns(rows) {
		if i == topRuns {
			break
		}
		fmt.Fprintf(w, "%s\t%s\t%s\t%d\t%d\t%d\t%d\t%d\t%s\t%s\t$%.2f\n", r.ID, r.Role, r.Req, r.Turns,
			r.Stats[Work].Turns, r.Stats[Context].Turns, r.Stats[Meta].Turns, r.Stats[Env].Turns,
			kilo(r.Base), kilo(r.CacheWrite), r.CostUSD)
	}
	_ = w.Flush()

	b.WriteString("\n按角色合计（轮数）\n")
	w = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "角色\tRun 数\t轮数\t工作\t找上下文\tforeman 杂事\t环境")
	roles := map[string][]Row{}
	for _, r := range rows {
		roles[r.Role] = append(roles[r.Role], r)
	}
	names := make([]string, 0, len(roles))
	for n := range roles {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		t, turns := totals(roles[n]), 0
		for _, r := range roles[n] {
			turns += r.Turns
		}
		fmt.Fprintf(w, "%s\t%d\t%d\t%d\t%d\t%d\t%d\n", n, len(roles[n]), turns,
			t[Work].Turns, t[Context].Turns, t[Meta].Turns, t[Env].Turns)
	}
	_ = w.Flush()

	b.WriteString("\n按类合计\n")
	w = tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "类别\t轮数\t估计新写入缓存")
	tot := totals(rows)
	var base int64
	for _, r := range rows {
		base += r.Base
	}
	for _, c := range Classes() {
		fmt.Fprintf(w, "%s\t%d\t%s\n", c.Name(), tot[c].Turns, kilo(tot[c].CacheWrite))
	}
	fmt.Fprintf(w, "首轮上下文（程序给的）\t-\t%s\n", kilo(base))
	_ = w.Flush()
	return b.String()
}
