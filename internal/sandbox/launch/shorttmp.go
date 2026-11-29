package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

const (
	shortTmpPrefix = "fm-"
	shortTmpTagLen = 6 // hex digits of the tag
)

// ShortTmpRoot is the directory the per-Run TMPDIRs live in (D-102): /tmp
// resolved to its real path (on macOS the symlink target, which is what srt sees).
func ShortTmpRoot() (string, error) { return filepath.EvalSymlinks("/tmp") }

// ShortTmpTag is the suffix of a Run's short TMPDIR name: six hex digits of a
// hash of the run directory path (<home>/runs/<run id>). Run ids repeat across
// FOREMAN_HOMEs (and across parallel tests), and /tmp is shared, so a name made
// of the run id alone would let one instance reuse, remove or sweep another's
// directory. The tag keeps the name stable for a Run, so a repeated Prepare
// finds its directory again.
func ShortTmpTag(runDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(runDir)))
	return hex.EncodeToString(sum[:])[:shortTmpTagLen]
}

// ShortTmpName is the directory name for a Run: fm-<run id>-<tag>.
func ShortTmpName(runID, tag string) string { return shortTmpPrefix + runID + "-" + tag }

// ParseShortTmp splits a directory name made by ShortTmpName.
func ParseShortTmp(name string) (runID, tag string, ok bool) {
	rest, ok := strings.CutPrefix(name, shortTmpPrefix)
	if !ok {
		return "", "", false
	}
	i := strings.LastIndexByte(rest, '-')
	if i < 1 || len(rest)-i-1 != shortTmpTagLen {
		return "", "", false
	}
	if _, err := hex.DecodeString(rest[i+1:]); err != nil {
		return "", "", false
	}
	return rest[:i], rest[i+1:], true
}

// ShortTmpPath is the short TMPDIR of a Run with this id and run directory
// (<home>/runs/<run id>).
func ShortTmpPath(runID, runDir string) (string, error) {
	if runID == "" || runID == "." || runID == ".." || strings.ContainsAny(runID, `/\`) || runDir == "" {
		return "", fmt.Errorf("launch: invalid run id %q or run directory %q for a short TMPDIR", runID, runDir)
	}
	root, err := ShortTmpRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, ShortTmpName(runID, ShortTmpTag(runDir)))
	if len(dir) > policy.MaxShortTmpLen {
		return "", fmt.Errorf("launch: short TMPDIR %s is %d bytes, limit %d (run id too long)", dir, len(dir), policy.MaxShortTmpLen)
	}
	return dir, nil
}

// EnsureShortTmp returns the Run's TMPDIR (0700), creating it when missing. It
// is idempotent: a repeated Prepare, or a restart, finds the same directory.
func EnsureShortTmp(runID, runDir string) (string, error) {
	dir, err := ShortTmpPath(runID, runDir)
	if err != nil {
		return "", err
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		if !errors.Is(err, os.ErrExist) {
			return "", err
		}
		if !ownedDir(dir) {
			return "", fmt.Errorf("launch: %s exists and is not a directory of this user", dir)
		}
	}
	return dir, nil
}

// ownedDir reports whether p is a real directory (not a link) owned by this user.
func ownedDir(p string) bool {
	fi, err := os.Lstat(p)
	if err != nil || !fi.IsDir() {
		return false
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Getuid()
}
