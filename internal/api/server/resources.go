package server

import "time"

// ResLine is the latest reading of one shared resource: Remaining of Limit,
// resetting at ResetsAt (zero when unknown). Model windows have Limit 100
// (percent).
type ResLine struct {
	Resource  string    `json:"resource"`
	Remaining int64     `json:"remaining"`
	Limit     int64     `json:"limit"`
	ResetsAt  time.Time `json:"resets_at"`
}

// Resources is the shared-resource part of Status (D-120 2): GitHub and model
// levels, GitHub calls of the last hour, and the alert conditions that hold.
type Resources struct {
	GitHub          []ResLine `json:"github,omitempty"`
	Models          []ResLine `json:"models,omitempty"`
	RESTLastHour    int64     `json:"rest_last_hour"`
	GraphQLLastHour int64     `json:"graphql_last_hour"`
	Alerts          []string  `json:"alerts,omitempty"`
	Quota           *Quota    `json:"quota,omitempty"` // model quota windows (D-515)
}

// Quota is the Claude Code quota the home page shows (D-515): the latest
// reading of each window and the used percent from which the gate pauses
// model work (100 minus its floor), so the page holds no threshold of its own.
type Quota struct {
	PausePct int64         `json:"pause_pct"`
	Windows  []QuotaWindow `json:"windows"` // 5h first, then 7d; empty when no reading was ever taken
}

// QuotaWindow is one window's reading. Stale marks a reading older than the
// meter's stale limit or one past its reset time.
type QuotaWindow struct {
	Harness       string    `json:"harness"`
	Account       string    `json:"account"` // "default" for claude; the model group slug for agy
	Window        string    `json:"window"`  // 5h or 7d
	UsedPct       int64     `json:"used_pct"`
	ResetsAt      time.Time `json:"resets_at"`
	MeasuredAt    time.Time `json:"measured_at"`
	Status        string    `json:"status"`
	Stale         bool      `json:"stale"`
	OverageStatus string    `json:"overage_status,omitempty"`
	OverageReason string    `json:"overage_reason,omitempty"`
	UsingOverage  bool      `json:"using_overage"`
	Source        string    `json:"source,omitempty"` // window or session that sent the reading (D-527)
	Reset         bool      `json:"reset,omitempty"`  // resets_at has passed and no newer reading came (D-527)
}
