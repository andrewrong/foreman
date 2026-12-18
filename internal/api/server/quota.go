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
// ResetsAt unix seconds. A window name the daemon does not know is skipped
// and logged by the hook, not refused (D-527).
type QuotaReading struct {
	Window   string  `json:"window"`
	UsedPct  float64 `json:"used_pct"`
	ResetsAt int64   `json:"resets_at"`
}

// QuotaCommand is the body of a POST to QuotaPath. The daemon stamps the
// receive time; the client does not choose it. Source names the window or
// session that sent the batch (D-527); it is kept with the stored reading.
type QuotaCommand struct {
	Harness string         `json:"harness"`
	Source  string         `json:"source,omitempty"`
	Windows []QuotaReading `json:"windows"`
}

func (s Source) mountQuota(mux *http.ServeMux) {
	jsonPost(mux, QuotaPath, s.Quota != nil, func(ctx context.Context, c QuotaCommand) (string, error) {
		if c.Harness != "claude" {
			if s.Logf != nil {
				s.Logf("quota: refused a batch from source %q: harness %q is not accepted", c.Source, c.Harness)
			}
			return "", fmt.Errorf("quota reports from harness %q are not accepted", c.Harness)
		}
		return "", s.Quota(ctx, c)
	})
}
