package launch

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/sandbox/nodemods"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// Layout of the project cache master FOREMAN_HOME/cache/<p>/ (access.yaml R0):
//
//	warm/gocache, warm/gomodcache  the live warm cache (immutable once swapped in)
//	warm/commit                    the default-branch commit it was warmed from
//	.lock                          shared by clones, exclusive for the swap
//
// foremand is the only writer; the directory is denyWrite for sessions.
const (
	warmDirName    = "warm"
	warmCommitName = "commit"
	swapLockName   = ".lock"
	goCacheName    = "gocache"
	goModCacheName = "gomodcache"
	// langFailedName lists the language warm-ups that failed (warm/<name>).
	langFailedName = "lang-failed"
	// warmFormatName holds warmFormat, the revision of what a warm-up produces
	// (D-159): a warm cache of another revision is rebuilt for the same commit.
	warmFormatName = "format"
	// warmFormat is bumped when a fix changes what a warm-up leaves in the
	// cache, so a cache built by the older code is not taken for current.
	// 2: pnpm's store lands in the staged cache (npm_config_store_dir).
	warmFormat = "2"
)

// WarmCurrent reports whether the warm cache in master was built from commit by
// a warm-up of the current format, so that nothing needs rebuilding. A cache
// without a readable dep-inputs record is not current (D-178): one adopted from
// before the record existed gets it from the next warm-up, which extends that
// version in place. The record may be empty; it must exist. The same holds for
// the tool-sig record (D-553): a version warmed before D-549 has none, and the
// requirement download (D-549 ②) can never trigger without it.
func WarmCurrent(master, commit string) bool {
	b, err := os.ReadFile(filepath.Join(master, warmDirName, warmFormatName))
	return commit != "" && WarmedCommit(master) == commit && err == nil && string(b) == warmFormat &&
		depInputsReadable(filepath.Join(master, warmDirName)) && toolSigsReadable(filepath.Join(master, warmDirName)) && nodeRecordReadable(filepath.Join(master, warmDirName))
}

// nodeRecordReadable reports whether version dir holds a node-inputs record
// (D-180); a cache without one, or whose pnpm units were captured by older code
// (D-557), is extended in place by the next warm-up.
func nodeRecordReadable(dir string) bool {
	rec, ok := nodemods.LoadRecord(dir)
	return ok && rec.Current()
}

// WarmedCommit returns the commit the warm cache in master was built from, or
// "" when there is none.
func WarmedCommit(master string) string {
	b, err := os.ReadFile(filepath.Join(master, warmDirName, warmCommitName))
	if err != nil {
		return ""
	}
	return string(b)
}

// flock takes an advisory lock on path (created when missing) and returns its release.
func flock(path string, how int) (func(), error) {
	f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), how); err != nil {
		f.Close()
		return nil, err
	}
	return func() { _ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN); f.Close() }, nil
}

// prepareCaches gives the run its caches (D-178). Under the lease on the warm
// version: GOMODCACHE and the pnpm store are read in place (pol.IsShared),
// GOCACHE is a private overlay directory over the read-only base (empty when
// the base is not served), a uv cache is a private tree that links into the
// version (uvFarm), with archive-v0 linked; a session checkout outlives the run
// dir, so a .venv linking into the farm of another Run is removed first (D-184)
// and archive-v0 is cloned when that fails; and any other cache is a clone.
// Without a lease or warm cache (or with noClone) every cache is an empty private directory, and a
// failed preparation leaves one too: a run must never fail because of its
// cache. A cache directory that already exists is kept (second command of a Run).
func prepareCaches(pol policy.Policy, lease *Lease, noClone bool) {
	dsts := map[string]string{goCacheName: pol.GoCache(), goModCacheName: pol.GoModCache()}
	for _, name := range pol.LangCaches() { // language profile caches (D-135)
		dsts[name] = pol.LangCache(name)
	}
	for name, dst := range dsts {
		if pol.IsShared(name) {
			continue // read in place from the leased version
		}
		if fi, err := os.Lstat(dst); err == nil {
			if fi.IsDir() && !isEmptyDir(dst) {
				continue
			}
			// A link or file planted in a reused run dir: never fill through it. An
			// empty directory is what a kept run dir got before the warm cache (or
			// this language's cache) existed (D-351): it holds nothing to keep, and
			// is replaced by the warm clone when there is one (Remove: empty only).
			_ = os.Remove(dst)
		}
		if !noClone && name != goCacheName {
			if src := cloneSource(pol, lease, name); src != "" {
				if err := cloneCache(src, dst, uvLinkable(pol, src)); err != nil {
					_ = os.RemoveAll(dst)
				}
			}
		}
		if _, err := os.Lstat(dst); err != nil {
			_ = os.MkdirAll(dst, 0o700)
		}
	}
}

// cloneSource is the directory the private cache name is cloned from: the
// requirement's own download when it has one (D-549), else the leased warm
// version's; "" when neither has it.
func cloneSource(pol policy.Policy, lease *Lease, name string) string {
	if rd := pol.ReqCacheDir(); rd != "" {
		if src := filepath.Join(rd, name); isDir(src) {
			return src
		}
	}
	if lease != nil {
		if src := filepath.Join(lease.Dir, name); isDir(src) {
			return src
		}
	}
	return ""
}

// cloneCache makes dst from the warm cache src: a uv cache as a farm (uvFarm;
// archive-v0 linked when linked is set, cloned otherwise) when its layout is the
// known one, a clone of the whole tree otherwise.
func cloneCache(src, dst string, linked bool) error {
	if isUvCache(src) {
		if err := uvFarm(src, dst, linked); err == nil {
			return nil
		}
		_ = os.RemoveAll(dst) // unknown layout or a failure: fall back to the clone
	}
	return CloneTree(src, dst)
}

// isEmptyDir reports whether p is a real (not linked) directory with no entry.
func isEmptyDir(p string) bool {
	if !isRealDir(p) {
		return false
	}
	es, err := os.ReadDir(p)
	return err == nil && len(es) == 0
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// CloneTree copies the directory src to the new path dst. On macOS (the
// production platform) it is an APFS clone (clonefile(2), the same copy-on-write
// as cp -c; same volume required: D-047 checks st_dev), falling back to a
// plain copy when the clone is refused. Elsewhere it is a plain recursive
// copy: production is macOS and CI caches are tiny. Modes are preserved.
func CloneTree(src, dst string) error {
	if fi, err := os.Stat(src); err != nil || !fi.IsDir() {
		return fmt.Errorf("launch: clone: %s is not a directory", src)
	}
	if _, err := os.Lstat(dst); err == nil {
		return fmt.Errorf("launch: clone: %s exists", dst)
	}
	if cloneDir(src, dst) == nil {
		return nil
	}
	_ = os.RemoveAll(dst)
	out, err := exec.Command("/bin/cp", "-R", src, dst).CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(dst)
		return errors.Join(fmt.Errorf("launch: clone %s: %w", src, err), errors.New(string(out)))
	}
	return nil
}

// uvLinkable reports whether the uv cache made from src links archive-v0:
// the checkout dies with the run dir, or the .venv directories of a
// session checkout that link into another Run's farm were dropped (D-184). Only a uv cache is asked.
func uvLinkable(pol policy.Policy, src string) bool {
	return isUvCache(src) && (repoInRunTmp(pol) || sessionVenvsReady(pol.SessionRepo()))
}

// repoInRunTmp reports whether the checkout of pol lies inside the run
// directory: it is then deleted with it, together with any .venv linking into
// the uv cache there. A session checkout outlives the Run: a .venv of another Run is
// dropped before the cache links (D-184, D-178 ⑥).
func repoInRunTmp(pol policy.Policy) bool {
	repo, tmp := pol.SessionRepo(), pol.RunTmp()
	if repo == "" || tmp == "" {
		return false
	}
	rel, err := filepath.Rel(tmp, repo)
	return err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
