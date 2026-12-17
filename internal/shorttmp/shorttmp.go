// Package shorttmp holds the size budget of the per-Run short TMPDIR
// (<tmp_root>/fm-<run id>-<tag>, D-102, D-499), shared by the config check, the
// sandbox policy, the launcher and the noter so the limit is written once.
package shorttmp

import (
	"strconv"
	"time"
)

const (
	// MaxLen is the longest short TMPDIR: a project test appends its own
	// TestName<rand>/001/ and a socket name and must stay under the 104-byte
	// sun_path of macOS.
	MaxLen = 32
	// Prefix starts the directory name of a Run's short TMPDIR.
	Prefix = "fm-"
	// TagLen is the number of hex digits of the tag that ends the name.
	TagLen = 6
	// MaxRunIDLen is the longest run id that is allowed to name a short TMPDIR;
	// the noter's id ("n" + 6 base-36 digits of the clock + 1 of a counter) is
	// the longest one.
	MaxRunIDLen = 8
	// MaxRootLen is the longest tmp_root (after symlinks) that still leaves room
	// for /fm-<run id>-<tag>.
	MaxRootLen = MaxLen - len("/") - len(Prefix) - MaxRunIDLen - len("-") - TagLen
)

// NoterRunID is the session id of one noter run: "n", the clock in base 36 (six
// digits until 2059) and one base-36 digit of the counter, so it fits
// MaxRunIDLen however many sessions the daemon has run.
func NoterRunID(now time.Time, seq int64) string {
	return "n" + strconv.FormatInt(now.Unix(), 36) + strconv.FormatInt(seq%36, 36)
}
