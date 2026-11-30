package claude

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	initLine  = `{"type":"system","subtype":"init","session_id":"s","model":"m","tools":[]}` + "\n"
	bashTimed = `{"type":"assistant","timestamp":"2026-11-30T10:00:00Z","message":{"content":[` +
		`{"type":"text","text":"running the suite"},` +
		`{"type":"tool_use","id":"b1","name":"Bash","input":{"command":"go test ./...","timeout":600000}}]}}` + "\n"
	bashPlain = `{"type":"assistant","message":{"content":[{"type":"tool_use","id":"b2","name":"Bash","input":{"command":"ls"}}]}}` + "\n"
	bashDone  = `{"type":"user","timestamp":"2026-11-30T10:09:00Z","message":{"content":[{"type":"tool_result","tool_use_id":"b1","content":"ok"}]}}` + "\n"
)

func TestStreamActivityTracksPendingBash(t *testing.T) {
	t.Run("pending bash with a timeout", func(t *testing.T) {
		act, err := ReadActivity(strings.NewReader(initLine + bashTimed))
		if err != nil {
			t.Fatal(err)
		}
		if act.PendingBashTimeout != 10*time.Minute {
			t.Errorf("pending timeout %s, want 10m (the tool's timeout is in milliseconds)", act.PendingBashTimeout)
		}
		if want := time.Date(2026, 11, 30, 10, 0, 0, 0, time.UTC); !act.LastEventAt.Equal(want) {
			t.Errorf("last event at %s, want %s", act.LastEventAt, want)
		}
		if !strings.Contains(act.Last, "tool_use Bash") || !strings.Contains(act.Last, "go test ./...") {
			t.Errorf("summary %q lacks the tool and its command", act.Last)
		}
	})
	t.Run("returned bash is no longer pending", func(t *testing.T) {
		act, err := ReadActivity(strings.NewReader(initLine + bashTimed + bashDone))
		if err != nil {
			t.Fatal(err)
		}
		if act.PendingBashTimeout != 0 {
			t.Errorf("pending timeout %s after the result came back, want none", act.PendingBashTimeout)
		}
		if act.Last != "user tool_result" {
			t.Errorf("summary %q, want the tool_result as the last event", act.Last)
		}
	})
	t.Run("pending bash without a timeout parameter", func(t *testing.T) {
		act, err := ReadActivity(strings.NewReader(bashPlain))
		if err != nil {
			t.Fatal(err)
		}
		if act.PendingBashTimeout != 0 || !strings.Contains(act.Last, "Bash") {
			t.Errorf("activity %+v, want no timeout and a Bash summary", act)
		}
	})
	t.Run("garbage and string content are skipped", func(t *testing.T) {
		in := "not json\n" + `{"type":"user","message":{"content":"plain text"}}` + "\n" + initLine
		act, err := ReadActivity(strings.NewReader(in))
		if err != nil || act.Last != "system/init" {
			t.Errorf("activity %+v err %v, want the init line as the last event", act, err)
		}
	})
}

func TestStreamActivityOfRunDir(t *testing.T) {
	dir := t.TempDir()
	if act, err := ActivityOf(dir); err != nil || act.Last != "" {
		t.Fatalf("no stdout.log: %+v %v, want an empty activity", act, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(initLine+bashTimed), 0o600); err != nil {
		t.Fatal(err)
	}
	act, err := ActivityOf(dir)
	if err != nil || act.PendingBashTimeout != 10*time.Minute {
		t.Fatalf("activity %+v err %v, want the pending Bash timeout", act, err)
	}
}

func TestRetryableApiErrorClassified(t *testing.T) {
	result := func(text string, isErr bool) string {
		return `{"type":"result","subtype":"success","is_error":` + map[bool]string{true: "true", false: "false"}[isErr] +
			`,"result":` + quote(text) + "}\n"
	}
	cases := []struct {
		name, text string
		isErr      bool
		want       bool
	}{
		{"overloaded", `API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`, true, true},
		{"internal server error", `API Error: 500 {"type":"error","error":{"type":"api_error"}}`, true, true},
		{"connection dropped", "API Error: Unable to connect to API (ECONNRESET)", true, true},
		{"rate limit is not retried", `API Error: 429 {"error":{"type":"rate_limit_error"}}`, true, false},
		{"login is not retried", "Not logged in - please run /login", true, false},
		{"auth wins over a retryable code", "API Error: 401 authentication_error (request 5029)", true, false},
		{"bad request", `API Error: 400 {"error":{"type":"invalid_request_error"}}`, true, false},
		{"a success that mentions 529", "fixed the 529 handling", false, false},
		{"plain failure", "ran out of turns", true, false},
	}
	for _, c := range cases {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "stdout.log"), []byte(initLine+result(c.text, c.isErr)), 0o600); err != nil {
			t.Fatal(err)
		}
		reason, got := RetryableEnd(dir)
		if got != c.want {
			t.Errorf("%s: retryable = %v (%q), want %v", c.name, got, reason, c.want)
		}
		if got && reason == "" {
			t.Errorf("%s: retryable without a reason", c.name)
		}
	}
	if _, ok := RetryableEnd(t.TempDir()); ok {
		t.Error("a run directory without stdout.log is not a retryable end")
	}
}

func quote(s string) string {
	b := strings.Builder{}
	b.WriteByte('"')
	for _, r := range s {
		if r == '"' || r == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	b.WriteByte('"')
	return b.String()
}
