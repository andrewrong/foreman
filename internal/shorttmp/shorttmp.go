// Package shorttmp holds the size budget of the per-Run short TMPDIR
// (<tmp_root>/fm-<run id>-<tag>, D-102, D-499), shared by the config check, the
// sandbox policy, the launcher and the noter so the limit is written once.
package shorttmp

import (
	"os"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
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

// RootEnv names the variable the daemon and the windows export with tmp_root
// (D-499, D-514).
const RootEnv = "FOREMAN_TMP_ROOT"

// RamRootEnv names the variable that holds the RAM-disk mount of the owner's
// machine (ram.env, D-502). It is a fallback for processes that have no
// exported tmp_root (D-529).
const RamRootEnv = "RAM_ROOT"

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// ScratchRoot is where scratch directories that are big and need no short path
// (clean checkouts, ship worktrees) go: the exported tmp_root when it is an
// existing directory, else a mounted RAM_ROOT short enough for socket paths
// (MaxRootLen), else "" so os.MkdirTemp uses the process's temp dir (D-529).
// A missing root is never an error: the RAM disk may be unmounted.
func ScratchRoot() string {
	if r := os.Getenv(RootEnv); r != "" && isDir(r) {
		return r
	}
	if r := os.Getenv(RamRootEnv); r != "" && len(r) <= MaxRootLen && isDir(r) {
		return r
	}
	return ""
}

// TestRoot is where a test makes the short-path directories it needs (unix
// socket paths are limited): ScratchRoot, so a test run from a window or by
// the ship gate writes to the RAM disk, else /tmp (D-514, D-529).
func TestRoot() string {
	if r := ScratchRoot(); r != "" {
		return r
	}
	return "/tmp"
}

// MinFreeEnv overrides MinFree (bytes), so a test can make a root look full.
const MinFreeEnv = "FOREMAN_TMP_MIN_FREE"

// MinFree is the free space the tmp root must have before a warm-up scratch or
// a GOCACHE overlay is put there (D-543). Measured on a real project: the
// warm-up scratch peaks at 0.44 GiB, the largest overlay is 0.8 GiB; 2 GiB
// leaves room for one of them and for the runs already there.
const MinFree uint64 = 2 << 30

// HasRoom reports whether root has MinFree bytes free. It is decided once,
// where a scratch or overlay is placed; an unreadable root counts as having
// room (the old behaviour; the later error says what is wrong).
func HasRoom(root string) bool {
	need := MinFree
	if v, err := strconv.ParseUint(os.Getenv(MinFreeEnv), 10, 64); err == nil {
		need = v
	}
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err != nil {
		return true
	}
	return uint64(st.Bavail)*uint64(st.Bsize) >= need
}
