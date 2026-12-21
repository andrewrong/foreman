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
	files, freed, err := TrimGoCache(cache, now, 24*time.Hour)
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
	if f, b, err := TrimGoCache(filepath.Join(cache, "missing"), now, 24*time.Hour); err != nil || f != 0 || b != 0 {
		t.Errorf("missing cache: %d %d %v", f, b, err)
	}
}
