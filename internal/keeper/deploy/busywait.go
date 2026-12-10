package deploy

import (
	"context"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// busyWait is one service's wait for an idle moment: when it began and
// whether busy_max has passed (then the deploy goes on, D-213).
type busyWait struct {
	since time.Time
	over  bool
}

// busyNow reports whether s is busy and, if so, why the deploy still waits.
// A busy_check that fails counts as busy (its error is part of why). After
// busy_max the answer is false, with one notice to the owner. A service the
// owner stopped runs nothing, so it never waits (D-212).
func (d *Deployer) busyNow(ctx context.Context, s *services.Service) (bool, string) {
	if len(s.BusyCheck) == 0 || spec(s).OwnerStopped() {
		return false, ""
	}
	if d.busyWaits == nil {
		d.busyWaits = map[string]*busyWait{}
	}
	busy, err := d.busy(ctx, s)
	if err == nil && !busy {
		delete(d.busyWaits, s.Name)
		return false, ""
	}
	w := d.busyWaits[s.Name]
	if w == nil {
		w = &busyWait{since: d.Clock.Now()}
		if f, ok := readPending(s); ok && !f.BusySince.IsZero() && f.Manual == "" {
			w.since = f.BusySince // the wait began before a keeper restart
		}
		d.busyWaits[s.Name] = w
	}
	if w.over {
		return false, ""
	}
	waited := d.Clock.Now().Sub(w.since)
	if waited >= s.BusyMax {
		w.over = true
		d.notify("服务 %s 忙了 %s，按上限照常%s", s.Name, humanDur(waited.Truncate(time.Minute)), d.busyWhat)
		return false, ""
	}
	why := fmt.Sprintf("等空闲（已等 %s，上限 %s）", humanDur(waited), humanDur(s.BusyMax))
	if err != nil {
		why += "；" + err.Error()
	}
	return true, why
}

// busySince is when name's current busy wait began, zero when none.
func (d *Deployer) busySince(name string) time.Time {
	if w := d.busyWaits[name]; w != nil {
		return w.since
	}
	return time.Time{}
}

// forgetBusy drops name's busy wait: its deploy was dropped or finished.
func (d *Deployer) forgetBusy(name string) { delete(d.busyWaits, name) }

func humanDur(v time.Duration) string {
	if v >= time.Hour && v%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", v/time.Hour)
	}
	return fmt.Sprintf("%d 分钟", int(v.Minutes()))
}

// waitIdle waits while busy_check reports busy (or fails), at most busy_max.
func (d *Deployer) waitIdle(ctx context.Context, s *services.Service) error {
	for {
		busy, why := d.busyNow(ctx, s)
		if !busy {
			return nil
		}
		d.showWait(s, why, true)
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
}
