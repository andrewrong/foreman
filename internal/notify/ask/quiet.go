package ask

import (
	"fmt"
	"time"
)

// Quiet is a daily window in which non-urgent messages wait. The zero value
// is never active.
type Quiet struct {
	start, end int // minutes after midnight
	on         bool
	loc        *time.Location
}

// ParseQuiet builds the window from the quiet_start, quiet_end and timezone
// keys of notify.toml (config validates them when it loads the file). Both
// ends empty means no window; an empty timezone means UTC.
func ParseQuiet(start, end, timezone string) (Quiet, error) {
	if start == "" && end == "" {
		return Quiet{}, nil
	}
	s, err := minutes(start)
	if err != nil {
		return Quiet{}, fmt.Errorf("quiet_start: %w", err)
	}
	e, err := minutes(end)
	if err != nil {
		return Quiet{}, fmt.Errorf("quiet_end: %w", err)
	}
	loc := time.UTC
	if timezone != "" {
		if loc, err = time.LoadLocation(timezone); err != nil {
			return Quiet{}, fmt.Errorf("timezone: %w", err)
		}
	}
	return Quiet{start: s, end: e, on: s != e, loc: loc}, nil
}

func minutes(hhmm string) (int, error) {
	t, err := time.Parse("15:04", hhmm)
	if err != nil {
		return 0, fmt.Errorf("%q is not HH:MM", hhmm)
	}
	return t.Hour()*60 + t.Minute(), nil
}

// Active reports whether t falls in the window. A window may wrap midnight
// (22:00 to 07:00); the end minute itself is outside.
func (q Quiet) Active(t time.Time) bool {
	if !q.on {
		return false
	}
	lt := t.In(q.loc)
	m := lt.Hour()*60 + lt.Minute()
	if q.start < q.end {
		return m >= q.start && m < q.end
	}
	return m >= q.start || m < q.end
}
