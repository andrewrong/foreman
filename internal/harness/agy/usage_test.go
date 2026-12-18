package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// test:agy-usage-parse (D-521 3): the real `agy usage --json` (agy 1.5.32)
// yields one reading per enabled bucket, keyed by group slug and window; the
// fraction is the REMAINING share; a disabled bucket and a malformed one are
// unknown and give no reading; a missing reset_time stays unknown.
func TestAgyUsageParse(t *testing.T) {
	raw, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseUsage(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := []Reading{
		{"gemini-models", "7d", 100, time.Date(2026, 12, 21, 7, 42, 27, 0, time.UTC)},
		// gemini-5h is disabled: no reading, never 0% used.
		{"claude-and-gpt-models", "7d", 79, time.Date(2026, 12, 24, 8, 52, 40, 0, time.UTC)},
		{"claude-and-gpt-models", "5h", 0, time.Time{}}, // no reset_time
	}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Group != want[i].Group || got[i].Window != want[i].Window || got[i].UsedPct != want[i].UsedPct || !got[i].ResetsAt.Equal(want[i].ResetsAt) {
			t.Fatalf("reading %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	// The tab-separated "response" text is ignored, even when it disagrees.
	skew := `{"response":"Gemini Models\tWeekly\t50%\t2030-01-01T00:00:00Z\n","command":{"data":{"groups":[{"name":"G One","buckets":[{"window":"5h","remaining_fraction":0.25}]}]}}}`
	if g, err := ParseUsage([]byte(skew)); err != nil || len(g) != 1 || g[0] != (Reading{"g-one", "5h", 75, time.Time{}}) {
		t.Fatalf("response text was not ignored: %+v %v", g, err)
	}
	// Only disabled or unreadable buckets: no reading, not an error.
	none := `{"command":{"data":{"groups":[{"name":"G","buckets":[{"window":"5h","disabled":true,"remaining_fraction":1},{"window":"monthly","remaining_fraction":0.5},{"window":"weekly"}]}]}}}`
	if g, err := ParseUsage([]byte(none)); err != nil || len(g) != 0 {
		t.Fatalf("unreadable buckets gave %+v %v", g, err)
	}
	for _, bad := range []string{``, `nope`, `{}`, `{"command":{"data":{"groups":[]}}}`, `{"models":[{"name":"x"}]}`} {
		if g, err := ParseUsage([]byte(bad)); err == nil {
			t.Fatalf("%q parsed to %+v", bad, g)
		}
	}
}

func script(t *testing.T, body string) string {
	p := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// test:agy-usage-run (D-521 3): `agy usage --json` is tried first and
// `agy -p /usage --output-format json` when the first form fails; a missing or
// too-old CLI or an API-key login is an UnavailableError, a plain failure is not.
func TestAgyUsageRun(t *testing.T) {
	ctx := context.Background()
	fixture, _ := os.ReadFile("testdata/usage.json")
	fix := filepath.Join(t.TempDir(), "usage.json")
	_ = os.WriteFile(fix, fixture, 0o600)

	first := Consult{Command: script(t, `[ "$1" = usage ] && cat `+fix+`; exit $?`)}
	if g, err := first.Usage(ctx); err != nil || len(g) != 3 {
		t.Fatalf("usage --json: %+v %v", g, err)
	}
	fallback := Consult{Command: script(t, `if [ "$1" = usage ]; then echo "error: unknown command usage" >&2; exit 2; fi; [ "$1" = -p ] && [ "$2" = /usage ] && cat `+fix)}
	if g, err := fallback.Usage(ctx); err != nil || len(g) != 3 {
		t.Fatalf("fallback: %+v %v", g, err)
	}
	var un *UnavailableError
	if _, err := (Consult{Command: filepath.Join(t.TempDir(), "absent")}).Usage(ctx); !errors.As(err, &un) {
		t.Fatalf("missing agy: %v", err)
	}
	old := Consult{Command: script(t, `echo "error: unknown command" >&2; exit 2`)}
	if _, err := old.Usage(ctx); !errors.As(err, &un) {
		t.Fatalf("too old: %v", err)
	}
	apikey := Consult{Command: script(t, `echo "usage needs an OAuth login; API key auth has no quota" >&2; exit 1`)}
	if _, err := apikey.Usage(ctx); !errors.As(err, &un) {
		t.Fatalf("api key: %v", err)
	}
	flaky := Consult{Command: script(t, `echo "connection reset" >&2; exit 1`)}
	if _, err := flaky.Usage(ctx); err == nil || errors.As(err, &un) {
		t.Fatalf("transient failure: %v", err)
	}
}
