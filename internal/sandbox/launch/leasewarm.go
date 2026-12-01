package launch

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// warmVersionMarker records, in the directory the Run's caches live in, the
// warm version they were made from.
const warmVersionMarker = ".warm-version"

// leaseWarm leases the warm cache version for one process of a Run and returns
// the policy extended with it (D-178). A Run directory reused by a retry or a
// second command keeps its version: the private uv cache links into it, so
// the same version is leased again while it exists; once it is gone those
// links are stale and are dropped, and the live version is leased instead.
// There being no warm cache, a failed lease, or noCache, give a nil lease and
// the policy unchanged: the Run then starts with empty private caches.
func (l Launcher) leaseWarm(pol policy.Policy, noCache bool) (*Lease, policy.Policy) {
	master := pol.ProjectCacheDir()
	if master == "" || noCache {
		return nil, pol
	}
	base := filepath.Dir(pol.GoCache())
	marker := filepath.Join(base, warmVersionMarker)
	var lease *Lease
	if b, err := os.ReadFile(marker); err == nil {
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
	}
	_ = os.MkdirAll(base, 0o700)
	_ = os.WriteFile(marker, []byte(lease.Name), 0o600)
	return lease, pol.WithWarm(l.warmFor(lease))
}

// warmFor describes what the Run may read in place from lease's version.
func (l Launcher) warmFor(lease *Lease) policy.Warm {
	w := policy.Warm{Dir: lease.Dir}
	for _, n := range policy.SharedCaches() {
		if isDir(filepath.Join(lease.Dir, n)) {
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
