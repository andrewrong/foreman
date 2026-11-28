package ask

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/BurntSushi/toml"
)

// Config is notify.toml (CF-08). Its keys are not yet in the keys table of
// spec/design/config.yaml, so this file is read here and not by config/schema.
type Config struct {
	ChatID     int64  `toml:"chat_id"`     // 0: notifications off
	QuietStart string `toml:"quiet_start"` // "HH:MM"; with quiet_end, the window without messages
	QuietEnd   string `toml:"quiet_end"`
	Timezone   string `toml:"timezone"` // IANA name for the window; empty: UTC
}

// ConfigPath is where the daemon looks for notify.toml under home.
func ConfigPath(home string) string { return filepath.Join(home, "config", "notify.toml") }

// LoadConfig reads notify.toml. A missing file is the zero Config (off).
// Unknown keys are refused, as in every other config file.
func LoadConfig(home string) (Config, error) {
	var c Config
	md, err := toml.DecodeFile(ConfigPath(home), &c)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Config{}, nil
	case err != nil:
		return Config{}, fmt.Errorf("config/notify.toml: %w", err)
	}
	if u := md.Undecoded(); len(u) > 0 {
		return Config{}, fmt.Errorf("config/notify.toml: unknown key %q", u[0].String())
	}
	if _, err := c.Quiet(); err != nil {
		return Config{}, fmt.Errorf("config/notify.toml: %w", err)
	}
	return c, nil
}

// Quiet is a daily window in which non-urgent messages wait. The zero value
// is never active.
type Quiet struct {
	start, end int // minutes after midnight
	on         bool
	loc        *time.Location
}

// Quiet parses the window of c.
func (c Config) Quiet() (Quiet, error) {
	if c.QuietStart == "" && c.QuietEnd == "" {
		return Quiet{}, nil
	}
	s, err := minutes(c.QuietStart)
	if err != nil {
		return Quiet{}, fmt.Errorf("quiet_start: %w", err)
	}
	e, err := minutes(c.QuietEnd)
	if err != nil {
		return Quiet{}, fmt.Errorf("quiet_end: %w", err)
	}
	loc := time.UTC
	if c.Timezone != "" {
		if loc, err = time.LoadLocation(c.Timezone); err != nil {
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
