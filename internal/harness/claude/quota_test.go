package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func runDirWith(t *testing.T, stream string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(stream), 0o600); err != nil {
		t.Fatal(err)
	}
	return dir
}

// test:usage-limit-result-is-quota-outcome (D-173): the recorded stdout of a
// session that hit the 5-hour subscription limit is recognised, with the reset
// time resolved in the zone the message names; the same message is not a
// retryable API error.
func TestUsageLimitResultIsQuotaOutcome(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "usage_limit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	dir := runDirWith(t, string(raw))
	kl, err := time.LoadLocation("Asia/Kuala_Lumpur")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 1, 10, 0, 5, 0, kl).UTC() // the host's zone must not matter
	at, ok := QuotaEnd(dir, now)
	if !ok {
		t.Fatal("the usage-limit stream was not recognised")
	}
	if want := time.Date(2026, 12, 1, 11, 30, 0, 0, kl); !at.Equal(want) {
		t.Errorf("reset at %v, want %v", at, want)
	}
	if reason, retry := RetryableEnd(dir); retry {
		t.Errorf("a usage limit is retryable: %q", reason)
	}
}

// test:claude-quota-and-overload-from-stderr (D-200): a session that died
// before any result event, leaving only stderr, is still recognised as the
// usage limit or a retryable API error.
func TestClaudeQuotaAndOverloadFromStderr(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name, stderr         string
		wantQuota, wantRetry bool
	}{
		{"usage limit", "Claude AI usage limit reached|1764590400", true, false},
		{"429", "API Error: status 429 rate_limit_error", true, false},
		{"529", "API Error: 529 overloaded_error", false, true},
		{"auth", "Invalid API key · Please run /login", false, false},
		{"unknown", "exit status 1", false, false},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(c.stderr), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok := QuotaEnd(dir, now); ok != c.wantQuota {
			t.Errorf("%s: QuotaEnd = %v, want %v", c.name, ok, c.wantQuota)
		}
		if _, ok := RetryableEnd(dir); ok != c.wantRetry {
			t.Errorf("%s: RetryableEnd = %v, want %v", c.name, ok, c.wantRetry)
		}
	}
}

// test:usage-limit-reset-time (D-173): the reset clock time is the next
// occurrence (tomorrow when it already passed today), 12am and 12pm are read
// right, a message without a time or zone still counts as the limit (zero
// time: the configured fallback applies), and other errors are not the limit.
func TestUsageLimitResetTime(t *testing.T) {
	kl, _ := time.LoadLocation("Asia/Kuala_Lumpur")
	now := time.Date(2026, 12, 1, 23, 0, 0, 0, kl)
	line := func(extra, text string) string {
		return `{"type":"result","is_error":true,` + extra + `"result":"` + text + `"}` + "\n"
	}
	limit := `"api_error_status":429,"api_error":"usage_limit_reached",`
	cases := []struct {
		name, stream string
		ok           bool
		want         time.Time
	}{
		{"already passed today: tomorrow", line(limit, "You've hit your 5-hour limit · resets 11:30am (Asia/Kuala_Lumpur)"), true, time.Date(2026, 12, 2, 11, 30, 0, 0, kl)},
		{"12am is midnight", line(limit, "You've hit your limit · resets 12am (Asia/Kuala_Lumpur)"), true, time.Date(2026, 12, 2, 0, 0, 0, 0, kl)},
		{"12pm is noon", line(limit, "You've hit your limit · resets 12:00pm (Asia/Kuala_Lumpur)"), true, time.Date(2026, 12, 2, 12, 0, 0, 0, kl)},
		{"another zone", line(limit, "You've hit your limit · resets 3pm (UTC)"), true, time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)},
		{"no time in the message", line(limit, "usage limit reached"), true, time.Time{}},
		{"unknown zone", line(limit, "You've hit your limit · resets 3pm (Nowhere/Land)"), true, time.Time{}},
		{"matched by text alone", line("", "You've hit your 5-hour limit · resets 3pm (UTC)"), true, time.Date(2026, 12, 2, 15, 0, 0, 0, time.UTC)},
		{"overloaded is not the limit", line(`"api_error_status":529,`, "overloaded_error"), false, time.Time{}},
		{"plain error", line("", "Not logged in"), false, time.Time{}},
		{"success mentioning the limit", `{"type":"result","is_error":false,"result":"You've hit your limit"}` + "\n", false, time.Time{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at, ok := QuotaEnd(runDirWith(t, c.stream), now)
			if ok != c.ok || !at.Equal(c.want) {
				t.Errorf("got (%v, %v), want (%v, %v)", at, ok, c.want, c.ok)
			}
		})
	}
}
