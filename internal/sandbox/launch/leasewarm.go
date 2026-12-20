package launch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// runsDirName holds, under the project cache (which no sandboxed process can
// write), one small file per Run directory naming the warm version its caches
// were made from. It must not live in the Run directory: a session writes
// there, and foremand (not sandboxed) trusts what it reads.
const runsDirName = ".runs"

// markerPath is the record of the Run directory base.
func markerPath(master, base string) string {
	h := sha256.Sum256([]byte(base))
	return filepath.Join(master, runsDirName, hex.EncodeToString(h[:8]))
}

// writeMarker replaces the record with a temp file and a rename, so it never
// writes through a link.
func writeMarker(master, base, name string) {
	p := markerPath(master, base)
	if os.MkdirAll(filepath.Dir(p), 0o700) != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(p), ".tmp-")
	if err != nil {
		return
	}
	_, werr := tmp.WriteString(name)
	if tmp.Close() != nil || werr != nil || os.Rename(tmp.Name(), p) != nil {
		os.Remove(tmp.Name())
	}
}

// leaseWarm leases the warm cache version for one process of a Run and returns
// the policy extended with it (D-178). A Run directory reused by a retry or a
// second command keeps its version: the private uv cache links into it, so
// the same version is leased again while it exists; once it is gone those
// links are stale and are dropped, and the live version is leased instead.
// A version leased for the first time, or in place of a gone one, also drops the
// full copies of its language caches the Run dir already has: they are not clones
// of it (D-485).
// There being no warm cache, a failed lease, or noCache, give a nil lease and
// the policy unchanged: the Run then starts with empty private caches.
func (l Launcher) leaseWarm(pol policy.Policy, noCache bool) (*Lease, policy.Policy) {
	master := pol.ProjectCacheDir()
	if master == "" || noCache {
		return nil, pol
	}
	base := filepath.Dir(pol.GoCache())
	var lease *Lease
	if b, err := os.ReadFile(markerPath(master, base)); err == nil {
		if lease, err = LeaseVersion(master, strings.TrimSpace(string(b))); err != nil {
			dropStaleFarms(pol)
			lease = nil
		}
	}
	if lease == nil {
		var err error
		if lease, err = LeaseWarm(master); err != nil {
			if !errors.Is(err, ErrNoWarm) {
				slog.Warn("warm cache not leased: the run starts with empty caches", "master", master, "err", err)
			}
			return nil, pol
		}
		dropLangCopies(pol, lease) // made before a version was warm, or from one that is gone (D-485)
	}
	writeMarker(master, base, lease.Name)
	return lease, pol.WithWarm(l.warmFor(pol, lease))
}

// warmFor describes what the Run may read in place from lease's version. A
// cache is shared only while the checkout has the dependency inputs the warm
// cache was built from (depsCompare) and the Run dir has no private copy of it
// yet; otherwise the Run clones it, as before D-178, so that a session which
// adds a module or a package finds a writable cache.
func (l Launcher) warmFor(pol policy.Policy, lease *Lease) policy.Warm {
	w := policy.Warm{Dir: lease.Dir}
	for _, n := range policy.SharedCaches() {
		if !isDir(filepath.Join(lease.Dir, n)) {
			continue
		}
		if _, err := os.Lstat(pol.LangCache(n)); err == nil {
			continue // already private in this Run dir: it keeps it
		}
		if rd := pol.ReqCacheDir(); rd != "" && isDir(filepath.Join(rd, n)) {
			continue // the requirement downloaded its own: cloned from there (D-549)
		}
		if known, same := depsCompare(lease.Dir, pol.SessionRepo(), n); known && same {
			w.Shared = append(w.Shared, n)
		}
	}
	if !isDir(filepath.Join(lease.Dir, goCacheName)) {
		return w
	}
	exe := l.GoCacheProg
	if exe == "" {
		var err error
		if exe, err = SelfExe(); err != nil {
			exe = ""
		}
	}
	if fi, err := os.Stat(exe); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 || !filepath.IsAbs(exe) || strings.ContainsAny(exe, " \t\"'\\") {
		slog.Warn("GOCACHEPROG helper unusable: the run starts with an empty GOCACHE", "exe", exe, "err", err)
		return w
	}
	w.ProgExe = exe
	return w
}

// dropStaleFarms removes the private caches of a Run that link into a warm
// version that no longer exists.
func dropStaleFarms(pol policy.Policy) {
	for _, name := range pol.LangCaches() {
		if dst := pol.LangCache(name); isUvCache(dst) {
			removeAllWritable(dst)
		}
	}
}
