package toolmise

import (
	"testing"
	"time"
)

func (r *rig) available(tool string) (version string, first time.Time) {
	a, ok, err := r.store.Available(tool)
	if err != nil {
		panic(err)
	}
	if !ok {
		return "", time.Time{}
	}
	return a.Version, a.FirstSeen
}

// test:toolmise-new-release-only-available (D-559): a newer upstream release is
// recorded as available and nothing else happens: no install, no hook, the
// locked version stays. A tool with no lock yet still gets one (below).
func TestToolmiseNewReleaseOnlyAvailable(t *testing.T) {
	r := newRig(t)
	r.cfg.PostInstall = []string{"/opt/hooks/relink"}
	r.settle()
	r.put("go", "1.27.5")
	r.mise.latest["go"] = "1.27.6"
	seen := r.clk.Now()
	r.tick(t)
	if got := r.changes(); len(got) != 0 {
		t.Fatalf("events %v, want no install, hook or table write", got)
	}
	if r.get("go") != "1.27.5" {
		t.Fatalf("locked go = %q, want unchanged 1.27.5", r.get("go"))
	}
	if v, first := r.available("go"); v != "1.27.6" || !first.Equal(seen) {
		t.Fatalf("available go = %q first seen %s, want 1.27.6 first seen %s", v, first, seen)
	}
	if v, _ := r.available("node"); v != "" {
		t.Fatalf("a current tool has an available record %q", v)
	}
}

// test:toolmise-available-first-seen-kept (D-559): the same release seen at the
// next check is still one record with its first-seen time.
func TestToolmiseAvailableFirstSeenKept(t *testing.T) {
	r := newRig(t)
	r.settle()
	r.put("go", "1.27.5")
	r.mise.latest["go"] = "1.27.6"
	seen := r.clk.Now()
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if v, first := r.available("go"); v != "1.27.6" || !first.Equal(seen) {
		t.Fatalf("available go = %q first seen %s, want 1.27.6 first seen %s", v, first, seen)
	}
	if got := r.changes(); len(got) != 0 {
		t.Fatalf("events %v, want none", got)
	}
}

// test:toolmise-newer-release-replaces-available (D-559): a still newer release
// replaces the record and starts its own first-seen time.
func TestToolmiseNewerReleaseReplacesAvailable(t *testing.T) {
	r := newRig(t)
	r.settle()
	r.put("go", "1.27.5")
	r.mise.latest["go"] = "1.27.6"
	r.tick(t)
	r.clk.Advance(6 * time.Hour)
	r.mise.latest["go"] = "1.28.0"
	r.tick(t)
	if v, first := r.available("go"); v != "1.28.0" || !first.Equal(r.clk.Now()) {
		t.Fatalf("available go = %q first seen %s, want 1.28.0 first seen now", v, first)
	}
	if r.get("go") != "1.27.5" {
		t.Fatalf("locked go = %q, want unchanged", r.get("go"))
	}
}

// test:toolmise-available-ends-when-locked (D-559): once the locked version has
// reached the release, or upstream no longer has a newer one, nothing is shown
// as available.
func TestToolmiseAvailableEndsWhenLocked(t *testing.T) {
	r := newRig(t)
	r.settle()
	r.put("go", "1.27.5")
	r.mise.latest["go"] = "1.27.6"
	r.tick(t)
	r.put("go", "1.27.6") // the owner-asked upgrade locks it (a later step)
	if v, _ := r.available("go"); v != "" {
		t.Fatalf("available go = %q after the lock reached it", v)
	}
	r.put("node", "26.0.0")
	r.mise.latest["node"] = "26.1.0"
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	r.put("node", "26.2.0") // locked beyond the release: the next check clears it
	r.clk.Advance(6 * time.Hour)
	r.tick(t)
	if v, _ := r.available("node"); v != "" {
		t.Fatalf("available node = %q although the lock is newer than upstream's latest", v)
	}
}
