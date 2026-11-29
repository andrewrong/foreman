package recover

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// The per-Run short TMPDIR (D-102) is fm-<run id>-<tag> directly under the real
// path of /tmp, where tag is six hex digits of a hash of the run directory
// path (internal/sandbox/launch.ShortTmpTag). This package may not import
// sandbox, so the few lines that find and remove it are repeated here and
// pinned by a test in internal/app. The tag makes a name belong to one
// FOREMAN_HOME: another instance's directory of the same run id is never
// removed or swept by this one.

const shortTmpTagLen = 6

func shortTmpTag(runDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(runDir)))
	return hex.EncodeToString(sum[:])[:shortTmpTagLen]
}

// shortTmpParse splits fm-<run id>-<tag>.
func shortTmpParse(name string) (runID, tag string, ok bool) {
	rest, ok := strings.CutPrefix(name, "fm-")
	if !ok {
		return "", "", false
	}
	i := strings.LastIndexByte(rest, '-')
	if i < 1 || len(rest)-i-1 != shortTmpTagLen {
		return "", "", false
	}
	for _, c := range rest[i+1:] {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", "", false
		}
	}
	return rest[:i], rest[i+1:], true
}

// RemoveShortTmp removes the short TMPDIR of the Run whose run directory is
// runDir (D-102). Only a real directory owned by this user is touched; an empty
// or missing root is not an error (the composition root supplies
// launch.ShortTmpRoot, tests supply none).
func RemoveShortTmp(root, runDir string) error {
	id, tag := filepath.Base(runDir), shortTmpTag(runDir)
	_, err := sweepShortTmp(root, func(rid, rtag string) bool { return rid != id || rtag != tag })
	return err
}

// SweepShortTmp is the startup half of D-102: it removes every fm-* directory
// under root that belongs to this home (the tag matches <home>/runs/<run id>)
// and whose Run is not live (pending, running or killing). It returns how many
// it removed.
func SweepShortTmp(root, home string, live map[string]bool) (int, error) {
	return sweepShortTmp(root, func(id, tag string) bool {
		return live[id] || tag != shortTmpTag(filepath.Join(RunsDir(home), id))
	})
}

// sweepShortTmp removes the fm-* directories that keep() rejects.
func sweepShortTmp(root string, keep func(runID, tag string) bool) (int, error) {
	if root == "" {
		return 0, nil
	}
	ents, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	var first error
	for _, e := range ents {
		id, tag, ok := shortTmpParse(e.Name())
		if !ok || keep(id, tag) {
			continue
		}
		p := filepath.Join(root, e.Name())
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		if err := removeTree(p); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		removed++
	}
	return removed, first
}
