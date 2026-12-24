package shorttmp

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func mkEntry(t *testing.T, dir, name string, size int, age time.Duration, now time.Time) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	when := now.Add(-age)
	if err := os.Chtimes(p, when, when); err != nil {
		t.Fatal(err)
	}
	return p
}

// test:tmp-gocache-trim-by-age (D-570): only cache entry files (<64 hex>-a/-d in
// two-hex subdirs) unused for longer than the bound go; younger entries, the
// subdirs, README, trim.txt and non-entry files stay, and the freed bytes are
// reported.
func TestTmpGocacheTrimByAge(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	h := strings.Repeat("ab", 32)
	h2 := strings.Repeat("cd", 32)
	old, young := 48*time.Hour, time.Hour
	gone := []string{
		mkEntry(t, filepath.Join(cache, "ab"), h+"-a", 1<<16, old, now),
		mkEntry(t, filepath.Join(cache, "ab"), h2+"-d", 1<<15, old, now),
	}
	keep := []string{
		mkEntry(t, filepath.Join(cache, "ab"), h2+"-a", 7, young, now),
		mkEntry(t, filepath.Join(cache, "cd"), "notes.txt", 7, old, now),
		mkEntry(t, filepath.Join(cache, "cd"), h+"-x", 7, old, now),
		mkEntry(t, filepath.Join(cache, "zz"), h+"-a", 7, old, now),
		mkEntry(t, cache, "README", 7, old, now),
		mkEntry(t, cache, "trim.txt", 7, old, now),
		mkEntry(t, cache, h+"-a", 7, old, now),
	}
	files, freed, _, err := TrimGoCache(cache, now, 24*time.Hour, 0)
	if err != nil {
		t.Fatal(err)
	}
	if files != 2 || freed != 3<<15 {
		t.Errorf("trimmed %d files / %d bytes, want 2 / %d", files, freed, 3<<15)
	}
	for _, p := range gone {
		if exists(p) {
			t.Errorf("%s is old and was not trimmed", p)
		}
	}
	for _, p := range append(keep, filepath.Join(cache, "ab"), filepath.Join(cache, "cd")) {
		if !exists(p) {
			t.Errorf("%s was removed", p)
		}
	}
	if f, b, _, err := TrimGoCache(filepath.Join(cache, "missing"), now, 24*time.Hour, 0); err != nil || f != 0 || b != 0 {
		t.Errorf("missing cache: %d %d %v", f, b, err)
	}
}

// test:tmp-gocache-trim-by-size (D-580): over the byte cap, entries go oldest
// mtime first until the cache is under it, even though every one is younger
// than the age bound; the age rule still applies first, non-entry files stay,
// and the size left is reported.
func TestTmpGocacheTrimBySize(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	h := func(c string) string { return strings.Repeat(c, 32) }
	expired := mkEntry(t, filepath.Join(cache, "ab"), h("ab")+"-a", 1<<16, 30*time.Hour, now)
	oldest := mkEntry(t, filepath.Join(cache, "ab"), h("cd")+"-d", 1<<16, 5*time.Hour, now)
	older := mkEntry(t, filepath.Join(cache, "cd"), h("ef")+"-a", 1<<16, 4*time.Hour, now)
	newer := mkEntry(t, filepath.Join(cache, "cd"), h("12")+"-a", 1<<16, 2*time.Hour, now)
	newest := mkEntry(t, filepath.Join(cache, "ef"), h("34")+"-d", 1<<16, time.Minute, now)
	trim := mkEntry(t, cache, "trim.txt", 500, 5*time.Hour, now)

	files, freed, left, err := TrimGoCache(cache, now, 24*time.Hour, 5<<15)
	if err != nil {
		t.Fatal(err)
	}
	if files != 3 || freed != 3<<16 || left != 2<<16 {
		t.Errorf("trimmed %d files / %d bytes leaving %d, want 3 / %d leaving %d", files, freed, left, 3<<16, 2<<16)
	}
	for _, p := range []string{expired, oldest, older} {
		if exists(p) {
			t.Errorf("%s should have been trimmed (age or oldest over the cap)", p)
		}
	}
	for _, p := range []string{newer, newest, trim} {
		if !exists(p) {
			t.Errorf("%s was removed although the cache is under the cap without it", p)
		}
	}
	if f, _, l, err := TrimGoCache(cache, now, 24*time.Hour, 5<<15); err != nil || f != 0 || l != 2<<16 {
		t.Errorf("under the cap: removed %d, left %d, err %v", f, l, err)
	}
}

// test:tmp-gocache-trim-counts-allocated-blocks (D-584): the cap is checked
// against what the file system allocates, not the apparent bytes: many tiny
// entries whose apparent total is far under the cap but whose blocks are over it
// are trimmed, and the bytes left are the allocated ones.
func TestTmpGocacheTrimCountsAllocatedBlocks(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	var paths []string
	for i := 0; i < 20; i++ {
		name := strings.Repeat("ab", 31) + fmt.Sprintf("%02x-a", i)
		paths = append(paths, mkEntry(t, filepath.Join(cache, "ab"), name, 100, time.Duration(3+i)*time.Hour, now))
	}
	// 20 files of 100 bytes are 2000 apparent bytes; the cap below is 2.5x that.
	files, freed, left, err := TrimGoCache(cache, now, 24*time.Hour, 5000)
	if err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Fatalf("20 tiny entries occupy more than 5000 bytes of blocks but nothing was trimmed (left %d)", left)
	}
	var onDisk int64
	for _, p := range paths {
		if fi, err := os.Stat(p); err == nil {
			onDisk += allocatedBytes(fi)
		}
	}
	if left != onDisk || left > 5000 {
		t.Errorf("left %d bytes, allocated on disk %d, cap 5000", left, onDisk)
	}
	if freed < int64(files)*100 {
		t.Errorf("freed %d bytes for %d files, less than their apparent size", freed, files)
	}
}

// test:tmp-gocache-trim-to-low-water (D-584): over the cap the trim goes down
// to 90% of it, not to the cap itself, so growth before the next sweep has
// room; at or under the cap nothing is removed.
func TestTmpGocacheTrimToLowWater(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	var paths []string
	for i := 0; i < 10; i++ {
		name := strings.Repeat("cd", 31) + fmt.Sprintf("%02x-d", i)
		paths = append(paths, mkEntry(t, filepath.Join(cache, "cd"), name, 1<<16, time.Duration(10-i)*time.Hour, now))
	}
	// Cap: 8 entries. 10 are over it; 90% of the cap holds 7 entries.
	files, _, left, err := TrimGoCache(cache, now, 24*time.Hour, 8<<16)
	if err != nil {
		t.Fatal(err)
	}
	if files != 3 || left != 7<<16 {
		t.Errorf("removed %d files leaving %d bytes, want 3 leaving %d (low water, not the cap)", files, left, 7<<16)
	}
	for i, p := range paths {
		if want := i >= 3; exists(p) != want {
			t.Errorf("entry %d exists=%v, want %v (oldest go first)", i, !want, want)
		}
	}
	if f, _, l, err := TrimGoCache(cache, now, 24*time.Hour, 8<<16); err != nil || f != 0 || l != 7<<16 {
		t.Errorf("under the cap: removed %d, left %d, err %v", f, l, err)
	}
}

// entryName is a cache entry file name unique per i.
func entryName(i int, suffix string) string {
	return strings.Repeat("cd", 31) + fmt.Sprintf("%02x-%s", i, suffix)
}

// test:go-cache-trim-spares-recent-entries (D-606, amends D-596): the grace
// protects only entries touched within GoCacheMinTrimAge (10 minutes), and only
// while the cache is under the cap without them: older entries go oldest first
// to the low-water mark, the recent ones stay once the cache is under the cap.
func TestGoCacheTrimSparesRecentEntries(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "gocache")
	now := time.Unix(1_800_000_000, 0)
	ages := []time.Duration{3 * time.Hour, time.Hour, 30 * time.Minute, 5 * time.Minute, time.Minute}
	var paths []string
	for i, age := range ages {
		paths = append(paths, mkEntry(t, filepath.Join(cache, "cd"), entryName(i, "d"), 1<<16, age, now))
	}
	// Five entries, cap of two: the three past the grace go, the two recent stay.
	files, _, left, err := TrimGoCache(cache, now, 24*time.Hour, 2<<16)
	if err != nil {
		t.Fatal(err)
	}
	if files != 3 || left != 2<<16 {
		t.Errorf("removed %d files leaving %d bytes, want 3 leaving %d", files, left, 2<<16)
	}
	for i, p := range paths {
		if want := i >= 3; exists(p) != want {
			t.Errorf("entry aged %v exists=%v, want %v", ages[i], !want, want)
		}
	}
}

// test:go-cache-trim-brings-cache-under-cap (D-606): the cache over its cap
// with every entry an hour old (inside the former 2h grace) is trimmed by
// itself, least recently used first, down to the low-water mark; and when even
// the recent entries are needed to get under the cap, the grace yields oldest
// first and stops as soon as the cache is under the cap.
func TestGoCacheTrimBringsCacheUnderCap(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	t.Run("all an hour old", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), "gocache")
		var paths []string
		for i := range 6 {
			age := time.Hour + time.Duration(6-i)*time.Minute // entry 0 is the oldest
			paths = append(paths, mkEntry(t, filepath.Join(cache, "cd"), entryName(i, "a"), 1<<16, age, now))
		}
		files, _, left, err := TrimGoCache(cache, now, 24*time.Hour, 3<<16)
		if err != nil || files != 4 || left != 2<<16 {
			t.Fatalf("removed %d, left %d, err %v; want 4 removed, %d left", files, left, err, 2<<16)
		}
		for i, p := range paths {
			if want := i >= 4; exists(p) != want {
				t.Errorf("entry %d exists=%v, want %v (oldest go first)", i, !want, want)
			}
		}
	})
	t.Run("recent entries yield", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), "gocache")
		ages := []time.Duration{3 * time.Hour, 5 * time.Minute, 4 * time.Minute, 3 * time.Minute, 2 * time.Minute}
		var paths []string
		for i, age := range ages {
			paths = append(paths, mkEntry(t, filepath.Join(cache, "cd"), entryName(i, "d"), 1<<16, age, now))
		}
		files, _, left, err := TrimGoCache(cache, now, 24*time.Hour, 2<<16)
		if err != nil || files != 3 || left != 2<<16 {
			t.Fatalf("removed %d, left %d, err %v; want 3 removed, %d left", files, left, err, 2<<16)
		}
		for i, p := range paths {
			if want := i >= 3; exists(p) != want {
				t.Errorf("entry aged %v exists=%v, want %v", ages[i], !want, want)
			}
		}
	})
}
