package loop

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// oldest is how long ago the entries a test expects to be trimmed were last
// used. Trim removes the least recently used files first, in batches of 500
// that each need the live version free of leases, and the seeded warm cache
// holds ~1000 files last used about a month before the fake clock. An entry
// younger than those is removed in the last batch, where a concurrent health
// session leasing the version makes the trim stop with "in use" (flaky under
// -parallel 4). An entry older than all of them goes in the first batch.
const oldest = 365 * 24 * time.Hour

// cacheEntry writes a Go cache file of the live warm version of master, last
// used age before now (atime and mtime), and returns its path.
func cacheEntry(t *testing.T, master string, i int, now time.Time, age time.Duration) string {
	t.Helper()
	live, err := launch.LiveVersion(master)
	if err != nil {
		t.Fatal(err)
	}
	name := fmt.Sprintf("%064x-d", i)
	p := filepath.Join(master, live, "gocache", name[:2], name)
	testkit.Mkdir(t, filepath.Dir(p))
	if err := os.WriteFile(p, make([]byte, 400), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, now.Add(-age), now.Add(-age)); err != nil {
		t.Fatal(err)
	}
	return p
}

// warmed builds the project's live warm version the way a daemon start does
// (no trimming), so later warms extend it in place and the entries a test
// seeds stay in the live version.
func warmed(t *testing.T, s *Scenario) {
	t.Helper()
	if l, err := launch.LeaseWarm(s.App.CacheDir); err != nil { // makes a plain warm dir version v-0
		t.Fatal(err)
	} else {
		l.Close()
	}
	cfg := s.Cfg
	cfg.CacheCapBytes = 1 << 40
	if c := s.App.WarmCache(context.Background(), cfg); !c.OK {
		t.Fatalf("first warm: %v", c)
	}
}

// trimLines are the "cache trim:" lines of the loop's output, one per run.
func trimLines(out string) []string {
	var l []string
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "cache trim: ") {
			l = append(l, ln)
		}
	}
	return l
}

// stepUntilTrimmed steps hourly, a few times at most, until p is gone and the
// last run was a complete one. The loop's own background work (a health
// check, an onboarding recheck) runs sandboxes that lease the live version, so
// a run due this tick can meet a lease, stop "in use" and be retried an hour
// later, by design (D-385); the day count of the test starts at the run that
// really finished.
func (sv *serving) stepUntilTrimmed(p string) {
	sv.t.Helper()
	for range 6 {
		l := trimLines(sv.out.String())
		if n := len(l); n > 0 && !strings.Contains(l[n-1], "skipped=") && gone(p) {
			return
		}
		sv.step(time.Hour)
	}
}

func gone(p string) bool { _, err := os.Lstat(p); return err != nil }

// test:serve-trims-cache-daily (D-385): the resident loop trims the warm cache
// of a project over its cap on its first tick and then once a day; entries used
// within five days stay; a version a session holds is left alone and retried
// after an hour; one log line per run; status shows the size.
func TestServeTrimsCacheDaily(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, noSeed, func(c *app.Config) { c.CacheCapBytes = 1 })
	warmed(t, s)
	master, now := s.App.CacheDir, s.Clk.Now()
	day := 24 * time.Hour
	lease, err := launch.LeaseWarm(master) // a session is running on the live version (and the plain warm dir becomes version v-0)
	if err != nil {
		t.Fatal(err)
	}
	oldA := cacheEntry(t, master, 1, now, oldest)
	recent := cacheEntry(t, master, 2, now, 2*day)

	sv := serve(t, s.App, s.Cfg, s.Clk, time.Hour, nil)
	<-sv.ticks
	if gone(oldA) {
		t.Fatal("an entry of a leased version was trimmed")
	}
	if !strings.Contains(sv.out.String(), "skipped=in use") {
		t.Errorf("the skipped run is not logged: %q", sv.out.String())
	}
	lease.Close()
	sv.step(time.Hour) // retried after an hour
	sv.stepUntilTrimmed(oldA)
	if !gone(oldA) {
		t.Error("the old entry survived the retry")
	}
	if gone(recent) {
		t.Error("an entry used two days ago was trimmed")
	}
	out := sv.out.String()
	lines := trimLines(out)
	if n := len(lines); n < 2 || !strings.HasPrefix(lines[n-1], "cache trim: "+s.App.ProjectID+" before=") || strings.Contains(lines[n-1], "skipped=") || strings.Contains(lines[n-1], "files=0 ") {
		t.Errorf("log lines = %q, want one per run, the last one a complete run that removed files", out)
	}
	if lines := s.App.CacheLines(); len(lines) != 1 || !strings.HasPrefix(lines[0], s.App.ProjectID+"  ") || !strings.Contains(lines[0], "GiB") {
		t.Errorf("status cache lines = %v", lines)
	}

	oldB := cacheEntry(t, master, 3, now, oldest)
	for range 22 { // 23 hours after the successful run: not yet
		sv.step(time.Hour)
	}
	if gone(oldB) {
		t.Fatal("trimmed again before a day passed")
	}
	sv.step(time.Hour)
	sv.step(time.Hour)
	sv.stepUntilTrimmed(oldB)
	if !gone(oldB) {
		t.Error("not trimmed a day after the last run")
	}
	sv.stop()
}

// test:warm-trims-cache (D-385): a warm trims the cache right after it, without
// waiting for the daily run.
func TestWarmTrimsCache(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, noSeed, func(c *app.Config) { c.CacheCapBytes = 1 })
	warmed(t, s)
	old := cacheEntry(t, s.App.CacheDir, 1, s.Clk.Now(), oldest)
	s.F.PushMain(map[string]string{"OTHER.txt": "moves main\n"}, "main moves")
	if c := s.App.WarmCache(context.Background(), s.Cfg); !c.OK {
		t.Fatalf("warm: %v", c)
	}
	if !gone(old) {
		t.Error("the warm after a push did not trim the cache")
	}
	if lines := s.App.CacheLines(); len(lines) != 1 || !strings.Contains(lines[0], "刚修剪") {
		t.Errorf("status cache lines = %v, want the trim of the warm to be reported", lines)
	}
}
