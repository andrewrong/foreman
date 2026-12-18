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
// to a statusLine command. A window without both fields, or whose fields are
// malformed, is skipped on its own (D-527): one bad entry never costs the
// other window. Input without rate_limits (or not JSON) yields nothing:
// unknown is never a reading.
func ParseStatusLine(raw []byte) []StatusWindow {
	var in struct {
		RateLimits map[string]json.RawMessage `json:"rate_limits"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil
	}
	var out []StatusWindow
	for _, w := range []struct{ key, name string }{{"five_hour", "5h"}, {"seven_day", "7d"}} {
		var l statusLimit
		if json.Unmarshal(in.RateLimits[w.key], &l) != nil || l.UsedPct == nil || l.ResetsAt == nil {
			continue
		}
		out = append(out, StatusWindow{Window: w.name, UsedPct: *l.UsedPct, ResetsAt: int64(*l.ResetsAt)})
	}
	return out
}
