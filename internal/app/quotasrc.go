package app

import (
	"context"
	"math"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

// quotaStaleAfter is how old a model quota reading may be before the status
// marks it stale (D-521): readings come from whichever window last rendered
// its statusLine, so a quiet half hour is normal, not a fault.
const quotaStaleAfter = 30 * time.Minute

// QuotaHook is the daemon side of the statusLine source (D-521): it merges the
// readings a window reported into the model quota. measured_at is the receive
// time, not anything the window claims.
func (a *App) QuotaHook(clk clock.Clock) func(ctx context.Context, c server.QuotaCommand) error {
	return func(_ context.Context, c server.QuotaCommand) error {
		for _, r := range c.Windows {
			pct := int64(math.Round(math.Min(math.Max(r.UsedPct, 0), 100)))
			a.Meters.ObserveModel(meter.ModelWindow{Harness: c.Harness, Account: quotaAccount, Window: r.Window,
				UsedPct: pct, ResetsAt: time.Unix(r.ResetsAt, 0), MeasuredAt: clk.Now(), Status: "allowed"})
		}
		return nil
	}
}
