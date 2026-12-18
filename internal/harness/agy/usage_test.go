package agy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// test:agy-usage-parse (D-521 3): per-model-group remaining/reset become used
// percent and reset time, whichever key spelling the CLI uses. The fixture
// format is an ASSUMPTION; real agy output was not available.
func TestAgyUsageParse(t *testing.T) {
	raw, err := os.ReadFile("testdata/usage.json")
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseUsage(raw)
	if err != nil {
		t.Fatal(err)
	}
	reset := time.Date(2026, 12, 18, 20, 0, 0, 0, time.UTC)
	want := []Group{{"gemini-pro", 38, reset}, {"gemini-flash", 0, reset}, {"claude-and-oss", 88, time.Unix(1797638400, 0)}}
	if len(got) != 3 {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i].Name != want[i].Name || got[i].UsedPct != want[i].UsedPct || !got[i].ResetsAt.Equal(want[i].ResetsAt) {
			t.Fatalf("group %d: got %+v want %+v", i, got[i], want[i])
		}
	}
	for _, bad := range []string{``, `nope`, `{}`, `{"models":[]}`, `{"models":[{"name":"x"}]}`} {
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
