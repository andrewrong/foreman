package app

import (
	"context"
	"math"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// quotaStaleAfter is how old a model quota reading may be before the status
// marks it stale (D-521): readings come from whichever window last rendered
// its statusLine, so a quiet half hour is normal, not a fault.
const quotaStaleAfter = 30 * time.Minute

// quotaDropLogEvery is how often one (source, window, reason) drop is logged
// (D-527): windows forward every 60s, so an unthrottled drop would fill the log.
const quotaDropLogEvery = 30 * time.Minute

// quotaDropLog throttles the lines about dropped readings.
type quotaDropLog struct {
	mu   sync.Mutex
	last map[string]time.Time
	n    map[string]int
}

// log calls logf with the line unless the same key was logged within the
// interval; the line says how many identical drops were held back.
func (d *quotaDropLog) log(now time.Time, key string, logf func(string, ...any), format string, args ...any) {
	if logf == nil {
		return
	}
	d.mu.Lock()
	if d.last == nil {
		d.last, d.n = map[string]time.Time{}, map[string]int{}
	}
	if at, ok := d.last[key]; ok && now.Sub(at) < quotaDropLogEvery {
		d.n[key]++
		d.mu.Unlock()
		return
	}
	held := d.n[key]
	d.last[key], d.n[key] = now, 0
	d.mu.Unlock()
	if held > 0 {
		format += " (%d identical drops held back since the last line)"
		args = append(args, held)
	}
	logf(format, args...)
}

// QuotaHook is the daemon side of the statusLine source (D-521): it merges the
// readings a window reported into the model quota. measured_at is the receive
// time, not anything the window claims. A window name the daemon does not know,
// and a reading without a reset time, is skipped and logged without costing the
// batch's other windows; a reading the merge drops (an earlier reset time) is
// logged too, each at most once per interval, with the sender (D-527).
func (a *App) QuotaHook(clk clock.Clock, logf func(string, ...any)) func(ctx context.Context, c server.QuotaCommand) error {
	var drops quotaDropLog
	return func(_ context.Context, c server.QuotaCommand) error {
		src := c.Source
		if src == "" {
			src = "unknown"
		}
		now := clk.Now()
		for _, r := range c.Windows {
			drop := func(kind, reason string, args ...any) {
				drops.log(now, src+"|"+r.Window+"|"+kind, logf,
					"quota: dropped %q reading from source %q: "+reason, append([]any{r.Window, src}, args...)...)
			}
			if r.Window != "5h" && r.Window != "7d" {
				drop("unknown", "unknown window name")
				continue
			}
			if r.ResetsAt <= 0 {
				drop("noreset", "missing resets_at")
				continue
			}
			pct := int64(math.Round(math.Min(math.Max(r.UsedPct, 0), 100)))
			cur, kept := a.Meters.ObserveModel(meter.ModelWindow{Harness: c.Harness, Account: quotaAccount, Window: r.Window,
				UsedPct: pct, ResetsAt: time.Unix(r.ResetsAt, 0), MeasuredAt: now, Status: "allowed", Source: src})
			if !kept {
				drop("older", "older than the kept reading (resets_at %d, kept %d from source %q)", r.ResetsAt, cur.ResetsAt.Unix(), cur.Source)
			}
		}
		return nil
	}
}
