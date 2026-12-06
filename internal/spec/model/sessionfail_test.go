package model

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassifySessionFailureKinds(t *testing.T) {
	cases := []struct {
		name string
		text string
		want FailureKind
	}{
		{"usage limit", "Claude AI usage limit reached|1764000000", FailQuota},
		{"rate limit error", `{"type":"error","error":{"type":"rate_limit_error","message":"x"}}`, FailQuota},
		{"429 status", "API Error: status 429 Too Many Requests", FailQuota},
		{"credit balance", "API Error: Your credit balance is too low to access the API", FailQuota}, // D-277
		{"529 overloaded", `API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}`, FailOverloaded},
		{"502 gateway", "API Error: HTTP 502 Bad Gateway", FailOverloaded},
		{"internal error", "Internal Server Error", FailOverloaded},
		{"not logged in", "Invalid API key · Please run /login", FailAuth},
		{"token expired", "OAuth token has expired", FailAuth},
		{"401", "API Error: 401 authentication_error", FailAuth},
		{"prompt too long", "Prompt is too long", FailContext},
		{"context beats 5xx words", "API Error 500: prompt is too long: 250000 tokens", FailContext},
		{"launcher pid", "launch: launcher did not record pid.json", FailSandbox},
		{"launcher line", "launcher: fork/exec /bin/x: operation not permitted", FailSandbox},
		{"a bare number is not a status", "panic at line 429 of main.go", ""},
		{"unknown", "exit status 1", ""},
		{"empty", "", ""},
	}
	for _, c := range cases {
		if got := ClassifyFailure(c.text); got != c.want {
			t.Errorf("%s: ClassifyFailure(%q) = %q, want %q", c.name, c.text, got, c.want)
		}
	}
}

func TestSessionTailKeepsEndOfOutput(t *testing.T) {
	write := func(dir, name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("stderr wins and is capped to its end", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, "stderr.log", strings.Repeat("a", 3*SessionTailBytes)+"\nrate_limit_error")
		write(dir, "stdout.log", "stdout text")
		tail, from, kind := SessionTail(dir)
		if from != "stderr" || kind != FailQuota || len(tail) != SessionTailBytes || !strings.HasSuffix(tail, "rate_limit_error") {
			t.Fatalf("got from=%q kind=%q len=%d", from, kind, len(tail))
		}
	})
	t.Run("stdout when stderr is empty, only its last line is judged", func(t *testing.T) {
		dir := t.TempDir()
		write(dir, "stdout.log", `{"text":"we discuss the rate limit here"}`+"\n"+`{"type":"result","is_error":false}`)
		tail, from, kind := SessionTail(dir)
		if from != "stdout" || kind != "" || !strings.Contains(tail, "rate limit") {
			t.Fatalf("got from=%q kind=%q tail=%q", from, kind, tail)
		}
		write(dir, "stdout.log", "chatter\nAPI Error: 529 overloaded")
		if _, _, kind = SessionTail(dir); kind != FailOverloaded {
			t.Fatalf("last line overloaded: kind = %q", kind)
		}
	})
	t.Run("no files", func(t *testing.T) {
		if tail, _, kind := SessionTail(t.TempDir()); tail != "" || kind != "" {
			t.Fatalf("got %q %q", tail, kind)
		}
	})
}
