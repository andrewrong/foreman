package services

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// The checkers of keeper (D-480).
const (
	CheckHealthFail = "health_fail"
	CheckErrorSpike = "error_spike"
	CheckDiskGrowth = "disk_growth"
	CheckQuiet      = "quiet"
)

// DefaultErrorPattern is what error_spike counts when the service sets none.
const DefaultErrorPattern = `(?i)\b(error|panic|fatal)\b`

// checkNames lists the checkers an off entry may name.
func checkNames() []string {
	return []string{CheckHealthFail, CheckErrorSpike, CheckDiskGrowth, CheckQuiet}
}

// Check is the optional [services.<name>.check] table: every checker is on
// with the defaults of the keeper, and the table turns one off or tunes it.
// quiet_after has no default: the quiet checker only runs where it is set.
type Check struct {
	Off          []string `toml:"off"`
	ErrorPattern string   `toml:"error_pattern"`
	QuietAfterS  string   `toml:"quiet_after"`
	DataDirS     string   `toml:"data_dir"`

	QuietAfter time.Duration  `toml:"-"`
	ErrorRe    *regexp.Regexp `toml:"-"`
	// DataDir is the directory disk_growth measures: <dir>/data by default, a
	// relative data_dir is under the service directory.
	DataDir string `toml:"-"`
}

// Enabled says the checker is not turned off.
func (c Check) Enabled(name string) bool { return !slices.Contains(c.Off, name) }

// finishCheck validates the table and fills its defaults; it needs s.Dir.
func (s *Service) finishCheck() error {
	var errs []error
	c := &s.Check
	names := checkNames()
	for _, n := range c.Off {
		if !slices.Contains(names, n) {
			errs = append(errs, fmt.Errorf("check.off %q is not one of %s", n, strings.Join(names, ", ")))
		}
	}
	pattern := c.ErrorPattern
	if pattern == "" {
		pattern = DefaultErrorPattern
	}
	var err error
	if c.ErrorRe, err = regexp.Compile(pattern); err != nil {
		errs = append(errs, fmt.Errorf("check.error_pattern: %w", err))
	}
	if c.QuietAfter, err = parseDur(c.QuietAfterS, 0, "check.quiet_after"); err != nil {
		errs = append(errs, err)
	}
	if s.IsInstall() && (c.QuietAfterS != "" || c.ErrorPattern != "") {
		errs = append(errs, errors.New("check.quiet_after and check.error_pattern need a process: an install service has no log"))
	}
	switch {
	case c.DataDirS == "":
		c.DataDir = filepath.Join(s.Dir, "data")
	case filepath.IsAbs(c.DataDirS):
		c.DataDir = filepath.Clean(c.DataDirS)
	case filepath.IsLocal(c.DataDirS):
		c.DataDir = filepath.Join(s.Dir, c.DataDirS)
	default:
		errs = append(errs, fmt.Errorf("check.data_dir %q must stay inside the service directory", c.DataDirS))
	}
	return errors.Join(errs...)
}
