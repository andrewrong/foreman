package server

import (
	"context"
	"fmt"
	"net/http"
)

// QuotaPath is the route a window's statusLine command reports its rate-limit
// readings to (D-521). A sandboxed window cannot write the DB, so the daemon
// merges and stores them.
const QuotaPath = "/v1/quota" // POST QuotaCommand

// QuotaReading is one window of a QuotaCommand: Window is "5h" or "7d",
// ResetsAt unix seconds.
type QuotaReading struct {
	Window   string  `json:"window"`
	UsedPct  float64 `json:"used_pct"`
	ResetsAt int64   `json:"resets_at"`
}

// QuotaCommand is the body of a POST to QuotaPath. The daemon stamps the
// receive time; the client does not choose it.
type QuotaCommand struct {
	Harness string         `json:"harness"`
	Windows []QuotaReading `json:"windows"`
}

func (s Source) mountQuota(mux *http.ServeMux) {
	jsonPost(mux, QuotaPath, s.Quota != nil, func(ctx context.Context, c QuotaCommand) (string, error) {
		if c.Harness != "claude" {
			return "", fmt.Errorf("quota reports from harness %q are not accepted", c.Harness)
		}
		for _, w := range c.Windows {
			if w.Window != "5h" && w.Window != "7d" {
				return "", fmt.Errorf("unknown quota window %q", w.Window)
			}
		}
		return "", s.Quota(ctx, c)
	})
}
