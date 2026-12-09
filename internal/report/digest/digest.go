// Package digest builds the owner's daily digest (D-124 ③): one Chinese
// Telegram message per day, grouped by project, made only from records
// (work.db, global.db and the git history of tracked branches). It never
// calls a model. The package knows nothing of Telegram or of privguard: the
// composition root hands it a sender, the quiet-window test and the redactor.
package digest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

const (
	// SendHour is the local hour (project time zone) the digest goes out.
	SendHour = 9
	// StallAfter is the idle time after which a requirement is marked.
	StallAfter = 3 * 24 * time.Hour
	// MaxPerSection caps each list of a project; the rest is counted.
	MaxPerSection = 5
	// maxRunes keeps the message inside Telegram's 4096-character limit.
	maxRunes = 3800
	// retryAfter spaces the attempts after a failed send.
	retryAfter = 10 * time.Minute

	metaLastSent = "digest.last_sent"
	metaSeenPre  = "digest.seen."
)

// Quota is one model quota window of the status resources section (D-120 2).
type Quota struct {
	Name      string
	Remaining int64 // percent
	ResetsAt  time.Time
}

// Digester builds and sends the digest.
type Digester struct {
	Work, Global *sqlite.DB
	Clock        clock.Clock
	// Loc is the project time zone: it decides "09:00", "yesterday", "today"
	// and "this week". Nil means UTC.
	Loc *time.Location
	// Projects lists the projects to show even when they have no requirement.
	Projects []string
	// Tracking is the set of tracking-only projects (shown as such). Their
	// finished requirements are read from the tracked_done table (D-125).
	Tracking map[string]bool
	// Live is the req_live tracker (D-331): when set, "昨天合并" becomes
	// "昨天上线" plus "已合并未上线" for the projects it tracks.
	Live *livetrack.Tracker
	// Quota returns the model quota windows; nil or empty when there is no
	// reading.
	Quota func(ctx context.Context) []Quota
	// Docs reports how far foreman's plan lags the merges and which documents
	// drifted from the code (D-143); nil, or a nil result, adds nothing.
	Docs func(ctx context.Context) *DocStatus
	// Waste returns the lines about the turns the Runs of [from, to) spent on
	// hunting for context, foreman housekeeping and the environment (D-166);
	// nil, or an empty result, adds nothing.
	Waste func(ctx context.Context, from, to time.Time) string
	// Runs returns the "需求记录" section (D-194 4) and the function that marks
	// the notes it shows as reported; Tick runs that after a successful send.
	// Nil, or an empty text, adds nothing.
	Runs func(ctx context.Context) (string, func(context.Context) error, error)
	// Send delivers the text; Quiet reports whether the owner's quiet window is
	// active at a time (nil: never); Redact replaces lines that must not leave
	// the machine and says how many (nil: leaves the text alone). An error from
	// Redact means nothing is sent: the text might hold a term.
	Send   func(ctx context.Context, text string) error
	Quiet  func(time.Time) bool
	Redact func(string) (string, int, error)
	// Logf receives failures; the text never contains record content.
	Logf func(format string, args ...any)

	nextTry time.Time                   // in memory: do not hammer a failing sender
	ackRuns func(context.Context) error // of the last Build: marks its run notes reported
}

func (d *Digester) logf(format string, args ...any) {
	if d.Logf != nil {
		d.Logf(format, args...)
	}
}

func (d *Digester) loc() *time.Location {
	if d.Loc == nil {
		return time.UTC
	}
	return d.Loc
}

// Tick sends the digest when it is due: the local time is at or after 09:00,
// no digest went out on this local date (persisted in global.db, so a restart
// does not repeat it), and the quiet window is not active. A due digest that
// meets the quiet window goes out at the first tick after the window ends,
// the same day. It reports whether a digest was sent.
func (d *Digester) Tick(ctx context.Context) (bool, error) {
	if d.Send == nil {
		return false, nil
	}
	now := d.Clock.Now()
	local := now.In(d.loc())
	if local.Hour() < SendHour {
		return false, nil
	}
	date := local.Format("2006-01-02")
	last, err := d.meta(ctx, metaLastSent)
	if err != nil || last == date {
		return false, err
	}
	if d.Quiet != nil && d.Quiet(now) {
		return false, nil
	}
	if now.Before(d.nextTry) {
		return false, nil
	}
	text, err := d.Build(ctx)
	if err != nil {
		d.nextTry = now.Add(retryAfter)
		return false, err
	}
	if err := d.Send(ctx, text); err != nil {
		d.nextTry = now.Add(retryAfter)
		return false, fmt.Errorf("digest: send: %w", err)
	}
	if d.ackRuns != nil {
		if err := d.ackRuns(ctx); err != nil {
			d.logf("digest: run notes were sent but not marked reported: %v", err)
		}
		d.ackRuns = nil
	}
	if err := d.setMeta(ctx, metaLastSent, date); err != nil {
		return true, fmt.Errorf("digest: sent, but the date was not saved (it may repeat after a restart): %w", err)
	}
	return true, nil
}

// Build reads the records and returns the message text, after redaction.
func (d *Digester) Build(ctx context.Context) (string, error) {
	now := d.Clock.Now()
	facts, err := d.loadFacts(ctx, now)
	if err != nil {
		return "", err
	}
	var q []Quota
	if d.Quota != nil {
		q = d.Quota(ctx)
	}
	var docs *DocStatus
	if d.Docs != nil {
		docs = d.Docs(ctx)
	}
	extra := docsText(docs)
	if d.Waste != nil {
		n := now.In(d.loc())
		today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, d.loc())
		if w := d.Waste(ctx, today.AddDate(0, 0, -1), today); w != "" {
			extra = "\n轮数\n" + w + extra
		}
	}
	d.ackRuns = nil
	if d.Runs != nil {
		rt, ack, err := d.Runs(ctx)
		if err != nil {
			d.logf("digest: run records: %v", err)
		} else if rt != "" {
			extra += rt
			d.ackRuns = ack
		}
	}
	text := render(now.In(d.loc()), facts, q, extra)
	if d.Redact != nil {
		var n int
		var err error
		if text, n, err = d.Redact(text); err != nil {
			return "", fmt.Errorf("digest: redaction unavailable, nothing sent: %w", err)
		}
		if n > 0 {
			text += fmt.Sprintf("\n注：%d 行含敏感内容，已隐去", n)
		}
	}
	return text, nil
}

func (d *Digester) meta(ctx context.Context, key string) (string, error) {
	var v string
	err := d.Global.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (d *Digester) setMeta(ctx context.Context, key, value string) error {
	return d.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?)
			ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	})
}

// firstSeen is when the digest first saw a requirement that has no Run, ask
// or other record with a time: the schema keeps no creation time, so the idle
// time of such a requirement (a tracking-only one) counts from this moment.
func (d *Digester) firstSeen(ctx context.Context, id string, now time.Time) (time.Time, error) {
	v, err := d.meta(ctx, metaSeenPre+id)
	if err != nil {
		return time.Time{}, err
	}
	if t, perr := time.Parse(time.RFC3339, v); perr == nil {
		return t, nil
	}
	return now, d.setMeta(ctx, metaSeenPre+id, now.UTC().Format(time.RFC3339))
}

// Stuck lists the requirements handed off or waiting (hold=foreman, owner or
// parked, or an open H5/H7 ask) with the time they entered that state; the live
// Runner escalates them after notify.stuck_after (D-331 6). A resumed
// requirement is in no list, and a new hand-off has a new time.
func (d *Digester) Stuck(ctx context.Context) ([]livetrack.Stuck, error) {
	now := d.Clock.Now()
	facts, err := d.loadFacts(ctx, now)
	if err != nil {
		return nil, err
	}
	var out []livetrack.Stuck
	seen := map[string]bool{}
	for _, p := range sortedProjects(facts) {
		for _, it := range facts[p].Handed {
			seen[it.ID] = true
			out = append(out, livetrack.Stuck{ID: it.ID, Title: it.Title, Since: now.Add(-it.Idle)})
		}
		for _, h := range facts[p].DevHolds {
			if !seen[h.ReqID] {
				seen[h.ReqID] = true
				out = append(out, livetrack.Stuck{ID: h.ReqID, Title: d.titleOf(ctx, h.ReqID), Since: h.Since})
			}
		}
	}
	idle, err := d.idleWaiting(ctx)
	if err != nil {
		return nil, err
	}
	for _, s := range idle {
		if !seen[s.ID] {
			out = append(out, s)
		}
	}
	return out, nil
}

// idleWaiting lists the unfinished blueprint requirements in a waiting state
// (reviewing, ci_wait, merging) with the entered_at the lifecycle persisted;
// rows without one (written before D-362) are unknown and skipped.
func (d *Digester) idleWaiting(ctx context.Context) ([]livetrack.Stuck, error) {
	var out []livetrack.Stuck
	err := d.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(json_extract(spec, '$.title'), ''), json_extract(bp, '$.state'), json_extract(bp, '$.entered_at')
			FROM requirements WHERE json_extract(bp, '$.state') IN ('reviewing', 'ci_wait', 'merging')
			AND COALESCE(json_extract(bp, '$.entered_at'), '') <> '' ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s livetrack.Stuck
			var at string
			if err := rows.Scan(&s.ID, &s.Title, &s.Idle, &at); err != nil {
				return err
			}
			if s.Since, err = time.Parse(time.RFC3339Nano, at); err != nil {
				continue
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}
