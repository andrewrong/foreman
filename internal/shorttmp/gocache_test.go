package shorttmp

import (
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
		mkEntry(t, filepath.Join(cache, "ab"), h+"-a", 100, old, now),
		mkEntry(t, filepath.Join(cache, "ab"), h2+"-d", 50, old, now),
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
	if files != 2 || freed != 150 {
		t.Errorf("trimmed %d files / %d bytes, want 2 / 150", files, freed)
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
	expired := mkEntry(t, filepath.Join(cache, "ab"), h("ab")+"-a", 100, 30*time.Hour, now)
	oldest := mkEntry(t, filepath.Join(cache, "ab"), h("cd")+"-d", 100, 5*time.Hour, now)
	older := mkEntry(t, filepath.Join(cache, "cd"), h("ef")+"-a", 100, 4*time.Hour, now)
	newer := mkEntry(t, filepath.Join(cache, "cd"), h("12")+"-a", 100, 2*time.Hour, now)
	newest := mkEntry(t, filepath.Join(cache, "ef"), h("34")+"-d", 100, time.Minute, now)
	trim := mkEntry(t, cache, "trim.txt", 500, 5*time.Hour, now)

	files, freed, left, err := TrimGoCache(cache, now, 24*time.Hour, 250)
	if err != nil {
		t.Fatal(err)
	}
	if files != 3 || freed != 300 || left != 200 {
		t.Errorf("trimmed %d files / %d bytes leaving %d, want 3 / 300 leaving 200", files, freed, left)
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
	if f, _, l, err := TrimGoCache(cache, now, 24*time.Hour, 250); err != nil || f != 0 || l != 200 {
		t.Errorf("under the cap: removed %d, left %d, err %v", f, l, err)
	}
}
