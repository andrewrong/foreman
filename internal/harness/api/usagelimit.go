package api

import (
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // the reset time names a zone; do not depend on the host's zoneinfo
)

// A subscription that reaches its usage limit ends every session at once with
// a result line like
//
//	{"is_error":true,"api_error_status":429,"api_error":"usage_limit_reached",
//	 "result":"You've hit your 5-hour limit · resets 11:30am (Asia/Kuala_Lumpur)"}
//
// Retrying is pointless until the window resets, and the failure is neither
// the step's nor foreman's: it is its own outcome class (D-173).

var (
	limitText  = regexp.MustCompile(`(?i)hit your .{0,40}limit|usage limit (reached|exceeded)`)
	resetClock = regexp.MustCompile(`(?i)resets?\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\s*(?:\(([A-Za-z_]+(?:/[A-Za-z_+\-0-9]+)*)\))?`)
)

// UsageLimit reports whether r is the usage-limit error. resetAt is the next
// occurrence after now of the clock time the message names, in the zone it
// names (the host's zone when it names none); zero when there is no time or it
// cannot be read, and the caller then falls back to a configured backoff.
func UsageLimit(r ResultEvent, now time.Time) (resetAt time.Time, ok bool) {
	if !r.IsError {
		return time.Time{}, false
	}
	if r.APIError != "usage_limit_reached" && !limitText.MatchString(r.Text) {
		return time.Time{}, false
	}
	return resetTime(r.Text, now), true
}

func resetTime(text string, now time.Time) time.Time {
	m := resetClock.FindStringSubmatch(text)
	if m == nil {
		return time.Time{}
	}
	hour, _ := strconv.Atoi(m[1])
	min := 0
	if m[2] != "" {
		min, _ = strconv.Atoi(m[2])
	}
	switch strings.ToLower(m[3]) {
	case "am":
		if hour == 12 {
			hour = 0
		}
	case "pm":
		if hour != 12 {
			hour += 12
		}
	}
	if hour > 23 || min > 59 {
		return time.Time{}
	}
	loc := now.Location()
	if m[4] != "" {
		l, err := time.LoadLocation(m[4])
		if err != nil {
			return time.Time{}
		}
		loc = l
	}
	n := now.In(loc)
	at := time.Date(n.Year(), n.Month(), n.Day(), hour, min, 0, 0, loc)
	if !at.After(now) {
		at = at.AddDate(0, 0, 1)
	}
	return at
}
