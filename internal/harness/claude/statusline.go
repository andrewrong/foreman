package claude

import "encoding/json"

// StatusWindow is one rate-limit window read from claude's statusLine JSON
// (D-521). Window uses the model_quota names "5h" and "7d".
type StatusWindow struct {
	Window   string
	UsedPct  float64 // 0..100
	ResetsAt int64   // unix seconds
}

type statusLimit struct {
	UsedPct  *float64 `json:"used_percentage"`
	ResetsAt *float64 `json:"resets_at"`
}

// ParseStatusLine extracts the rate-limit windows from the JSON claude pipes
// to a statusLine command. A window without both fields is skipped, and input
// without rate_limits (or not JSON) yields nothing: unknown is never a reading.
func ParseStatusLine(raw []byte) []StatusWindow {
	var in struct {
		RateLimits struct {
			FiveHour *statusLimit `json:"five_hour"`
			SevenDay *statusLimit `json:"seven_day"`
		} `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var out []StatusWindow
	for _, w := range []struct {
		name string
		l    *statusLimit
	}{{"5h", in.RateLimits.FiveHour}, {"7d", in.RateLimits.SevenDay}} {
		if w.l == nil || w.l.UsedPct == nil || w.l.ResetsAt == nil {
			continue
		}
		out = append(out, StatusWindow{Window: w.name, UsedPct: *w.l.UsedPct, ResetsAt: int64(*w.l.ResetsAt)})
	}
	return out
}
