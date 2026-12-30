// Package privreview is the daily privacy review of the public repositories
// registered in privguard (D-660). It only reminds: nothing waits for it.
package privreview

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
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
	noteLost     = "提醒未写入"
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
	// Unreviewed are the parts privguard gave up on, an open item like a finding.
	Unreviewed []string `json:"unreviewed,omitempty"`
	Running    string   `json:"running,omitempty"` // being read; still set means cut off
	// Why keeps, per pending repository, why the last attempt did not finish it.
	Why map[string]string `json:"why,omitempty"`
	// Known are, per repository, the finding ids of its last successful review
	// before this day (D-691). A record from before D-691 has none.
	Known map[string][]string `json:"known"`
}

// interrupted records a repository whose review was killed. privguard may have
// moved past content it never reported, so a later clean run does not undo it.
func (st *state) interrupted() {
	if st.Running != "" {
		st.Failed = union(st.Failed, []string{st.Running + "：复查被中断，结果可能不全"})
		st.Running = ""
	}
}

// Owner is where a run tells what it found.
type Owner struct {
	Note  func(context.Context, string) error // leaves a note for the owner
	Limit int                                 // the longest note, in bytes
	Log   func(string)                        // the daemon's log
}

// Daily runs the review off the caller's goroutine, one run at a time.
type Daily struct {
	on, busy atomic.Bool
	// bound puts the attempt limit on a run; nil is attemptLimit.
	bound func(context.Context) (context.Context, context.CancelFunc)
}

// Tick starts the day's review, or its next attempt, when it is due. It is off
// without a program. home is FOREMAN_HOME.
func (d *Daily) Tick(ctx context.Context, cfg schema.PrivacyReview, home string, db *sqlite.DB, clk clock.Clock, wg *sync.WaitGroup, to Owner) {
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
		st = state{Day: now.Format(time.DateOnly), Known: st.known()}
	}
	bound := d.bound
	if bound == nil {
		bound = func(ctx context.Context) (context.Context, context.CancelFunc) {
			return context.WithTimeout(ctx, attemptLimit) // real-clock: bounds a real subprocess
		}
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer d.busy.Store(false)
		attempt(ctx, bound, runner{cfg: cfg, home: home}, st, now, db, to)
	}()
}

// attempt reviews the pending repositories once. The attempt is recorded before
// it starts, so a daemon stopped in the middle does not repeat it at once, and
// after each repository, because privguard does not say everything twice.
func attempt(ctx context.Context, bound func(context.Context) (context.Context, context.CancelFunc), r runner, st state, now time.Time, db *sqlite.DB, to Owner) {
	st.interrupted() // the daemon died during the last attempt
	if st.Known == nil {
		st.Known = map[string][]string{} // a day begun before D-691
	}
	st.Attempts, st.Last, st.Next = st.Attempts+1, now, now.Add(retryAfter)
	repos, err := r.repos()
	if st.Attempts == 1 {
		for _, p := range repos {
			st.Repos = append(st.Repos, p.Name)
		}
		st.Pending = slices.Clone(st.Repos)
	}
	if err != nil {
		st.Failed = union(st.Failed, []string{err.Error()})
	}
	if save(ctx, db, st) != nil {
		return
	}
	run, cancel := bound(ctx)
	defer cancel()
	if st.read(ctx, run, r, repos, db) != nil {
		return
	}
	if ctx.Err() != nil { // the daemon is stopping: keep what was read
		_ = save(context.WithoutCancel(ctx), db, st)
		return
	}
	st.interrupted() // the attempt limit
	st.closeDay(ctx, to)
	_ = save(ctx, db, st)
}

// read reviews the pending repositories until run is over, saving after each
// one. Its error is a state that could not be saved.
func (st *state) read(ctx, run context.Context, r runner, repos []repo, db *sqlite.DB) error {
	if st.Why == nil {
		st.Why = map[string]string{}
	}
	for _, name := range slices.Clone(st.Pending) {
		if run.Err() != nil {
			break
		}
		drop := func() { st.Pending = slices.DeleteFunc(st.Pending, func(s string) bool { return s == name }) }
		i := slices.IndexFunc(repos, func(p repo) bool { return p.Name == name })
		if i < 0 {
			st.Failed = append(st.Failed, name+"："+cmp.Or(st.Why[name], "尚未复查")+"（已从登记中移除）")
			drop()
			continue
		}
		st.Running = name
		if err := save(ctx, db, *st); err != nil {
			return err
		}
		res := r.review(run, repos[i])
		st.CostUSD += res.cost
		st.Findings = union(st.Findings, res.findings)
		st.Unread = union(st.Unread, res.unread)
		st.Unreviewed = union(st.Unreviewed, res.unreviewed)
		if run.Err() != nil {
			break // killed: Running stays set
		}
		st.Running = ""
		if res.retry {
			st.Why[name] = res.failure
		} else {
			drop()
			if res.failure != "" {
				st.Failed = append(st.Failed, name+"："+res.failure)
			}
		}
		if err := save(ctx, db, *st); err != nil {
			return err
		}
	}
	return nil
}

// closeDay ends the day once nothing is pending or the attempts are used up,
// leaves the owner its note and logs every finding, for what the note has no
// room for.
func (st *state) closeDay(ctx context.Context, to Owner) {
	if st.Done = len(st.Pending) == 0 || st.Attempts >= maxAttempts; !st.Done {
		return
	}
	for _, name := range st.Pending {
		st.Failed = append(st.Failed, name+"："+cmp.Or(st.Why[name], "没有读完"))
	}
	st.Pending = nil
	fresh, old := st.split()
	for _, line := range fresh {
		to.Log("privacy review finding (new): " + line)
	}
	for _, line := range old {
		to.Log("privacy review finding (old): " + line)
	}
	if text := st.note(to.Limit); text != "" && to.Note(ctx, text) != nil {
		st.Failed = append(st.Failed, noteLost)
	}
}

// split parts the findings into those not in the known set and the others.
func (st state) split() (fresh, old []string) {
	for _, line := range st.Findings {
		name, _, _ := strings.Cut(line, " ")
		if slices.Contains(st.Known[name], findingID(line)) {
			old = append(old, line)
		} else {
			fresh = append(fresh, line)
		}
	}
	return fresh, old
}

// findingID is privguard's stable id, which ends a finding's line in brackets.
func findingID(line string) string {
	return strings.TrimSuffix(line[strings.LastIndex(line, "[")+1:], "]")
}

// known is the set the next day starts from. Only a repository reviewed without
// a failure replaces its ids, and none does when the owner got no note.
func (st state) known() map[string][]string {
	out := map[string][]string{}
	if st.Known == nil { // nothing yet, or a record from before D-691
		return out
	}
	maps.Copy(out, st.Known)
	if slices.Contains(st.Failed, noteLost) {
		return out
	}
	for _, name := range st.Repos {
		if slices.ContainsFunc(st.Failed, func(f string) bool { return strings.HasPrefix(f, name+"：") }) {
			continue
		}
		var ids []string
		for _, line := range st.Findings {
			if strings.HasPrefix(line, name+" ") {
				ids = append(ids, findingID(line))
			}
		}
		out[name] = ids
	}
	return out
}

func union(a, b []string) []string {
	for _, s := range b {
		if !slices.Contains(a, s) {
			a = append(a, s)
		}
	}
	return a
}

// note is what the owner is told, "" for a day with nothing new to say: places
// and categories only, never the matched text. Of the older findings it gives
// the count. What does not fit in limit bytes is counted, not cut.
func (st state) note(limit int) string {
	fresh, old := st.split()
	sections := []struct {
		title string
		lines []string
	}{{"失败", st.Failed}, {"新发现", fresh}, {"模型答不出（看过后执行 privguard review dismiss <id>），未复查", st.Unreviewed}, {"未读全，请自己看", st.Unread}}
	head := "隐私复查 " + st.Day + "（只提醒，不挡推送）"
	older := ""
	if len(old) > 0 {
		older = fmt.Sprintf("\n此前已报、仍未处理 %d 处", len(old))
	}
	var parts []string // one per line of a list, the first with its title
	total := len(head) + len(older)
	for _, s := range sections {
		title := fmt.Sprintf("\n%s %d 处：", s.title, len(s.lines))
		for _, line := range s.lines {
			parts = append(parts, title+"\n- "+line)
			total += len(parts[len(parts)-1])
			title = ""
		}
	}
	switch {
	case len(parts) == 0:
		return ""
	case total <= limit:
		return head + strings.Join(parts, "") + older
	}
	const rest = "\n还有 %d 处未列出"
	room := limit - len(older) - len(fmt.Sprintf(rest, len(parts)))
	text, listed := head, 0
	for ; listed < len(parts) && len(text)+len(parts[listed]) <= room; listed++ {
		text += parts[listed]
	}
	return text + older + fmt.Sprintf(rest, len(parts)-listed)
}

// Lines is the status line of the review; none while it is off.
func (d *Daily) Lines(db *sqlite.DB) []string {
	if !d.on.Load() {
		return nil
	}
	st, err := load(context.Background(), db)
	switch {
	case err != nil:
		return []string{"记录读取失败"}
	case st.Day == "":
		return []string{"尚未运行"}
	}
	verdict := "完成"
	switch {
	case !st.Done:
		verdict = fmt.Sprintf("未完成（第 %d/%d 次），将重试", st.Attempts, maxAttempts)
	case len(st.Failed) > 0:
		verdict = "失败"
	case len(st.Unreviewed) > 0:
		verdict = "有内容未复查"
	case len(st.Unread) > 0:
		verdict = "未读全"
	}
	fresh, old := st.split()
	line := fmt.Sprintf("%s %s，仓库 %s，发现 %d 处（新增 %d，此前已报仍未处理 %d），费用 $%.2f", st.Last.Format("2006-01-02 15:04"), verdict, strings.Join(st.Repos, "、"), len(st.Findings), len(fresh), len(old), st.CostUSD)
	if len(st.Unread) > 0 {
		line += fmt.Sprintf("，%d 处未读全", len(st.Unread))
	}
	if len(st.Unreviewed) > 0 {
		line += fmt.Sprintf("，%d 处未复查：%s", len(st.Unreviewed), strings.Join(st.Unreviewed, "、"))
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
