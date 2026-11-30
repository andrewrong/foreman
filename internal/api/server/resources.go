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
}
