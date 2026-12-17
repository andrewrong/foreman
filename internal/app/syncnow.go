package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

// SyncNowEvery is the least time between two allowed sync-now calls, for the
// whole daemon, not per caller (D-506).
const SyncNowEvery = time.Minute

const opSyncNow = "sync_now"

// SyncNow is the web console's "sync now" (D-506). A call within SyncNowEvery
// of the last allowed one is refused with the wait; otherwise the next mirror
// pass reads every served repository at once, whatever its own schedule says
// (the loop's next tick starts it; GitHub is read by that pass, never here).
// Every call, allowed or refused, is a web_audit row. The last allowed row is
// also the rate limit's memory, so a restart does not reset it.
func (a *App) SyncNow(ctx context.Context, clk clock.Clock, source string) server.SyncNowReply {
	a.syncNowMu.Lock()
	defer a.syncNowMu.Unlock()
	now := clk.Now().UTC()
	last, err := a.lastSyncNow(ctx)
	if err != nil {
		return server.SyncNowReply{Reason: "无法读取上次同步记录：" + err.Error(), RetryAfterSeconds: 1}
	}
	if wait := SyncNowEvery - now.Sub(last); !last.IsZero() && wait > 0 {
		secs := int(math.Ceil(wait.Seconds()))
		reason := fmt.Sprintf("同步过于频繁，请 %d 秒后再试", secs)
		a.auditWeb(ctx, now, source, "refused", reason)
		return server.SyncNowReply{Reason: reason, RetryAfterSeconds: secs}
	}
	if err := a.auditWeb(ctx, now, source, "allowed", ""); err != nil {
		return server.SyncNowReply{Reason: "无法写入审计记录：" + err.Error(), RetryAfterSeconds: 1}
	}
	a.ghForce.Store(true)
	return server.SyncNowReply{Allowed: true, Message: "已请求立即同步"}
}

func (a *App) lastSyncNow(ctx context.Context) (time.Time, error) {
	var ts string
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT COALESCE(MAX(ts), '') FROM web_audit WHERE op = ? AND result = 'allowed'`, opSyncNow).Scan(&ts)
	})
	if err != nil || ts == "" {
		return time.Time{}, err
	}
	t, perr := time.Parse(time.RFC3339Nano, ts)
	if perr != nil {
		return time.Time{}, errors.New("unreadable audit time " + ts)
	}
	return t, nil
}

func (a *App) auditWeb(ctx context.Context, now time.Time, source, result, reason string) error {
	return a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO web_audit (ts, op, source, result, reason) VALUES (?, ?, ?, ?, ?)`,
			now.Format(time.RFC3339Nano), opSyncNow, source, result, reason)
		return err
	})
}
