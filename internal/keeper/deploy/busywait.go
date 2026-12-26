package deploy

import (
	"context"
	"fmt"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// busyWait is one service's wait for an idle moment: when it began and
// whether busy_max has passed (then the deploy goes on, D-213).
type busyWait struct {
	since time.Time
	over  bool
}

// busyNow reports whether s is busy and, if so, why the deploy still waits. A
// busy_check that fails counts as busy, and failed is its error. After
// busy_max the answer is false, with one notice to the owner. A service the
// owner stopped runs nothing, so it never waits (D-212).
func (d *Deployer) busyNow(ctx context.Context, s *services.Service) (busy bool, why string, failed error) {
	if len(s.BusyCheck) == 0 || Spec(s).OwnerStopped() {
		return false, "", nil
	}
	if d.busyWaits == nil {
		d.busyWaits = map[string]*busyWait{}
	}
	busy, failed = supervise.BusyCheck(ctx, s.BusyCheck, s.Dir, d.auxEnv(s, ""), s.BusyCodes())
	if failed == nil && !busy {
		delete(d.busyWaits, s.Name)
		return false, "", nil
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
		return false, "", failed
	}
	waited := d.Clock.Now().Sub(w.since)
	if waited >= s.BusyMax {
		w.over = true
		d.notify("服务 %s 忙了 %s，按上限照常%s", s.Name, humanDur(waited.Truncate(time.Minute)), d.busyWhat)
		return false, "", failed
	}
	why = fmt.Sprintf("等空闲（已等 %s，上限 %s）", humanDur(waited), humanDur(s.BusyMax))
	if failed != nil {
		why += "；" + failed.Error()
	}
	return true, why, failed
}

func humanDur(v time.Duration) string {
	if v >= time.Hour && v%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", v/time.Hour)
	}
	return fmt.Sprintf("%d 分钟", int(v.Minutes()))
}

// waitIdle waits while busy_check reports busy (or fails), at most busy_max.
func (d *Deployer) waitIdle(ctx context.Context, s *services.Service) error {
	for {
		busy, why, _ := d.busyNow(ctx, s)
		if !busy {
			return nil
		}
		d.showWait(s, why, true)
		if err := d.wait(ctx, BusyEvery); err != nil {
			return err
		}
	}
}
