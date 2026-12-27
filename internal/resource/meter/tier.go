package meter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The model tier switch (D-651): the stored mode says which tier the sessions
// started from now on run in.
const (
	ModeAuto   = "auto"
	ModeHigh   = "high"
	ModeNormal = "normal"
)

// The tier a session runs in, as recorded on its run; auto picks one of them.
const (
	TierHigh   = ModeHigh
	TierNormal = ModeNormal
)

const (
	modeKey = "model_tier"      // meta: the mode the owner set; absent means auto
	autoKey = "model_tier_auto" // meta: in auto, the tier of the last session started

	// auto enters high when each window has at least autoEnterPct percent left
	// and no less than the percentage of the window still to come; it stays
	// there down to autoStayPct, and autoStayLag points behind the clock.
	autoEnterPct = 30
	autoStayPct  = 15
	autoStayLag  = 10
)

// TierState is the stored mode, the tier in effect and, in auto, why.
type TierState struct {
	Mode, Tier, Reason string
}

// ReadTier is the tier a session starting now would run in.
func ReadTier(ctx context.Context, tx *sql.Tx, now time.Time, windows []ModelWindow) (TierState, error) {
	mode, err := metaValue(ctx, tx, modeKey)
	if err != nil {
		return TierState{}, err
	}
	if mode == ModeHigh || mode == ModeNormal {
		return TierState{Mode: mode, Tier: mode}, nil
	}
	last, err := metaValue(ctx, tx, autoKey)
	if err != nil {
		return TierState{}, err
	}
	tier, reason := autoTier(now, windows, last == TierHigh)
	return TierState{Mode: ModeAuto, Tier: tier, Reason: reason}, nil
}

// autoTier compares what is left of each window of each Claude account with the
// time left until its reset. An account without a current reading of a window
// makes the tier normal, and every account in the way is named.
func autoTier(now time.Time, windows []ModelWindow, wasHigh bool) (string, string) {
	var accounts []string
	for _, w := range windows {
		if w.Harness == "claude" && !slices.Contains(accounts, w.Account) {
			accounts = append(accounts, w.Account)
		}
	}
	slices.Sort(accounts)
	if len(accounts) == 0 {
		accounts = []string{""} // no reading at all: every window is missing
	}
	tier := TierHigh
	var reasons []string
	for _, win := range []tierWindow{{"5h", 5 * time.Hour}, {"7d", 7 * 24 * time.Hour}} {
		var low string
		var fails []string
		lowest := int64(101)
		for _, account := range accounts {
			left, ok, why := win.read(now, windows, account, wasHigh)
			if len(accounts) > 1 {
				why = "账号 " + account + " " + why
			}
			switch {
			case !ok:
				fails = append(fails, why)
			case left < lowest:
				lowest, low = left, why
			}
		}
		if len(fails) > 0 {
			tier = TierNormal
			reasons = append(reasons, fails...)
		} else {
			reasons = append(reasons, low)
		}
	}
	return tier, strings.Join(reasons, "；")
}

// tierWindow is one quota window auto looks at.
type tierWindow struct {
	name string
	span time.Duration
}

// read is the worst current reading of the window for account: the percentage
// left, whether it is enough for high, and the words for it.
func (t tierWindow) read(now time.Time, windows []ModelWindow, account string, wasHigh bool) (left int64, enough bool, why string) {
	found := false
	for _, w := range windows {
		if w.Harness != "claude" || w.Account != account || w.Window != t.name || now.Sub(w.MeasuredAt) > StaleAfter || !w.ResetsAt.After(now) {
			continue
		}
		l := 100 - w.UsedPct
		if w.Status == "rejected" {
			l = 0
		}
		if found && l >= left {
			continue
		}
		toCome := int64(w.ResetsAt.Sub(now) * 100 / t.span)
		found, left, enough = true, l, l >= autoEnterPct && l >= toCome
		if wasHigh {
			enough = l >= autoStayPct && l >= toCome-autoStayLag
		}
		why = fmt.Sprintf("%s 剩余 %d%%，距重置还有 %s", t.name, max(l, 0), until(w.ResetsAt.Sub(now)))
	}
	if !found {
		why = t.name + " 额度读数缺失或过期"
	}
	return left, enough, why
}

func until(d time.Duration) string {
	m := int(d / time.Minute)
	if m >= 24*60 {
		return fmt.Sprintf("%dd%dh", m/(24*60), m/60%24)
	}
	return fmt.Sprintf("%dh%02dm", m/60, m%60)
}

// Line is the owner-facing description of the state.
func (s TierState) Line() string {
	name := map[string]string{ModeAuto: "自动", ModeHigh: "高配", ModeNormal: "普通"}
	if s.Mode != ModeAuto {
		return "模型档位：" + name[s.Mode] + "（手动设定）"
	}
	return fmt.Sprintf("模型档位：自动（当前%s；原因：%s）", name[s.Tier], s.Reason)
}

// txWriter is the database the mode is stored in.
type txWriter interface {
	Write(ctx context.Context, fn func(*sql.Tx) error) error
}

// TierNow gives the tier a session starting now runs in. It records nothing.
func TierNow(now func() time.Time, windows func() []ModelWindow) func(context.Context, *sql.Tx) (string, error) {
	return func(ctx context.Context, tx *sql.Tx) (string, error) {
		s, err := ReadTier(ctx, tx, now(), windows())
		return s.Tier, err
	}
}

// TierStarted remembers, in auto, the tier of a session that started: the
// hysteresis of the next choice.
func TierStarted(ctx context.Context, tx *sql.Tx, tier string) error {
	mode, err := metaValue(ctx, tx, modeKey)
	if err != nil || mode == ModeHigh || mode == ModeNormal {
		return err
	}
	return setMeta(ctx, tx, autoKey, tier)
}

// TierCommand sets the mode, or with an empty mode only reads it, and returns
// the resulting line. It touches no session already started.
func TierCommand(db txWriter, now func() time.Time, windows func() []ModelWindow) func(context.Context, string) (string, error) {
	return func(ctx context.Context, mode string) (string, error) {
		if mode != "" && mode != ModeAuto && mode != ModeHigh && mode != ModeNormal {
			return "", fmt.Errorf("unknown model tier %q: want %s|%s|%s", mode, ModeAuto, ModeHigh, ModeNormal)
		}
		var s TierState
		err := db.Write(ctx, func(tx *sql.Tx) error {
			if mode != "" { // an explicit choice also forgets what auto chose before
				if err := setMeta(ctx, tx, modeKey, mode); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, autoKey); err != nil {
					return err
				}
			}
			var err error
			s, err = ReadTier(ctx, tx, now(), windows())
			return err
		})
		return s.Line(), err
	}
}

func metaValue(ctx context.Context, tx *sql.Tx, key string) (v string, err error) {
	err = tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func setMeta(ctx context.Context, tx *sql.Tx, key, value string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}
