package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/shorttmp"
)

const (
	shortTmpPrefix = shorttmp.Prefix
	shortTmpTagLen = shorttmp.TagLen // hex digits of the tag
)

// TmpRootEnv names the variable that moves the temp root (D-499): the directory
// the per-Run TMPDIRs and the warm-up dirs live in. Compose sets it from
// runtime.toml tmp_root; unset or empty means /tmp. (An environment variable,
// not a package variable: MD-13.)
const TmpRootEnv = shorttmp.RootEnv

// UseTmpRoot makes root the temp root of this process; an empty root keeps the
// current one.
func UseTmpRoot(root string) error {
	if root == "" {
		return nil
	}
	return os.Setenv(TmpRootEnv, root)
}

// ShortTmpRoot is the directory the per-Run TMPDIRs live in (D-102): the
// configured tmp_root (D-499) or /tmp, resolved to its real path (on macOS the
// symlink target, which is what srt sees). A configured root that is missing or
// not a directory is an error, never a silent fallback to /tmp.
func ShortTmpRoot() (string, error) {
	root := os.Getenv(TmpRootEnv)
	if root == "" {
		return filepath.EvalSymlinks("/tmp")
	}
	real, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("launch: tmp_root %s: %w", root, err)
	}
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("launch: tmp_root %s is not a directory", root)
	}
	return real, nil
}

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
		return dir, nil
	}
	noteShortTmp(dir)
	return dir, nil
}

// RemoveShortTmp removes the short TMPDIR of a Run (see ShortTmpPath), a
// leftover of an earlier attempt that was killed. Only a directory of this user
// is touched; a missing one is not an error. The caller must know that no
// process of that Run is alive.
func RemoveShortTmp(runID, runDir string) error {
	dir, err := ShortTmpPath(runID, runDir)
	if err != nil {
		return err
	}
	if !ownedDir(dir) {
		return nil
	}
	return os.RemoveAll(dir)
}

// HoldTmp is shorttmp.HoldDir: the tmp sweep leaves dir alone until release.
func HoldTmp(dir string) (release func()) { return shorttmp.HoldDir(dir) }

// shortTmpLogEnv names a file that EnsureShortTmp appends the directories it
// creates to, when set. RunTrackingShortTmp sets it for a test binary; in
// production it is unset and nothing is recorded. (A file named by the
// environment, not a package variable: MD-13.)
const shortTmpLogEnv = "FOREMAN_SHORT_TMP_LOG"

// noteShortTmp records a directory that EnsureShortTmp has just created.
func noteShortTmp(dir string) {
	path := os.Getenv(shortTmpLogEnv)
	if path == "" {
		return
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(dir + "\n") // one short write: atomic under O_APPEND
}

// RunTrackingShortTmp is for TestMain: it calls run (m.Run) and afterwards
// removes every short TMPDIR that EnsureShortTmp created meanwhile, in any
// test of the binary, parallel or not, passing or failing. The short
// directories live in the shared /tmp (their names are limited to
// policy.MaxShortTmpLen bytes), so a test cannot put them under t.TempDir();
// without this each test run leaves some behind for good.
func RunTrackingShortTmp(run func() int) int {
	logDir, err := os.MkdirTemp("", "fmtrack")
	if err != nil {
		return run()
	}
	defer os.RemoveAll(logDir)
	logFile := filepath.Join(logDir, "dirs")
	if os.WriteFile(logFile, nil, 0o600) != nil {
		return run()
	}
	prev, had := os.LookupEnv(shortTmpLogEnv)
	os.Setenv(shortTmpLogEnv, logFile)
	defer func() {
		if had {
			os.Setenv(shortTmpLogEnv, prev)
		} else {
			os.Unsetenv(shortTmpLogEnv)
		}
		b, _ := os.ReadFile(logFile)
		for _, d := range strings.Split(string(b), "\n") {
			if d != "" {
				removeAllWritable(d)
			}
		}
	}()
	return run()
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

// GoCacheInTmp reports whether the private GOCACHE overlay of a Run in runDir
// belongs in the Run's short TMPDIR (D-543): a tmp root is configured, so the
// TMPDIR sits on its RAM disk, and runDir is not itself under that root (a
// persistent health directory keeps its overlay there across runs and prunes it).
func GoCacheInTmp(runDir string) bool {
	if os.Getenv(TmpRootEnv) == "" {
		return false
	}
	root, err := ShortTmpRoot()
	if err != nil {
		return false
	}
	if !shorttmp.HasRoom(root) {
		slog.Warn("tmp root is short of free space: go cache overlay in the run dir", "root", root)
		return false
	}
	if real, err := filepath.EvalSymlinks(runDir); err == nil {
		runDir = real
	}
	rel, err := filepath.Rel(root, runDir)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	slog.Info("go cache overlay in the tmp root", "root", root)
	return true
}
