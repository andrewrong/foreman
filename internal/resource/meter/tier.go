package meter

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
	autoKey = "model_tier_auto" // meta: the tier auto chose at the last launch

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

// autoTier compares what is left of each Claude window with the time left until
// its reset; the worst account counts, and a window without a current reading
// makes the tier normal.
func autoTier(now time.Time, windows []ModelWindow, wasHigh bool) (string, string) {
	tier := TierHigh
	var reasons []string
	for _, win := range []struct {
		name string
		span time.Duration
	}{{"5h", 5 * time.Hour}, {"7d", 7 * 24 * time.Hour}} {
		found, ok, why := false, true, ""
		lowest := int64(101)
		for _, w := range windows {
			if w.Harness != "claude" || w.Window != win.name || now.Sub(w.MeasuredAt) > StaleAfter || !w.ResetsAt.After(now) {
				continue
			}
			left := 100 - w.UsedPct
			if w.Status == "rejected" {
				left = 0
			}
			toCome := int64(w.ResetsAt.Sub(now) * 100 / win.span)
			enough := left >= autoEnterPct && left >= toCome
			if wasHigh {
				enough = left >= autoStayPct && left >= toCome-autoStayLag
			}
			found, ok = true, ok && enough
			if left < lowest {
				lowest, why = left, fmt.Sprintf("%s 剩余 %d%%，距重置还有 %s", win.name, max(left, 0), until(w.ResetsAt.Sub(now)))
			}
		}
		if !found {
			ok, why = false, win.name+" 额度读数缺失或过期"
		}
		if !ok {
			tier = TierNormal
		}
		reasons = append(reasons, why)
	}
	return tier, strings.Join(reasons, "；")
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

// TierAtLaunch gives the tier a session starting now runs in, and remembers
// what auto chose, which is the hysteresis of its next choice.
func TierAtLaunch(now func() time.Time, windows func() []ModelWindow) func(context.Context, *sql.Tx) (string, error) {
	return func(ctx context.Context, tx *sql.Tx) (string, error) {
		s, err := ReadTier(ctx, tx, now(), windows())
		if err != nil || s.Mode != ModeAuto {
			return s.Tier, err
		}
		return s.Tier, setMeta(ctx, tx, autoKey, s.Tier)
	}
}

// TierCommand sets the mode, or with an empty mode only reads it, and returns
// the resulting line. It touches no session already started.
func TierCommand(db txWriter, now func() time.Time, windows func() []ModelWindow) func(context.Context, string) (string, error) {
	return func(ctx context.Context, mode string) (string, error) {
		if mode != "" && mode != ModeAuto && mode != ModeHigh && mode != ModeNormal {
			return "", fmt.Errorf("unknown model tier %q: want %s, %s or %s", mode, ModeAuto, ModeHigh, ModeNormal)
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
