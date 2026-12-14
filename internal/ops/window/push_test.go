package window

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// drainOut decodes what the drain hook printed.
func drainOut(t *testing.T, s string) (event, ctx string) {
	t.Helper()
	var o struct {
		Hook struct {
			Event string `json:"hookEventName"`
			Ctx   string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(s), &o); err != nil {
		t.Fatalf("hook output %q: %v", s, err)
	}
	return o.Hook.Event, o.Hook.Ctx
}

// A running window reads its mailbox from the hooks of its own settings: at the
// next prompt and after each tool call, not only when it starts (D-428).
// test:window-drain-hook (D-428)
func TestWindowDrainHook(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	for _, ev := range []string{"UserPromptSubmit", "PostToolUse"} {
		g := r.settings().Hooks[ev]
		want := "FOREMAN_HOME='" + r.home + "' '" + r.exe + "' window _drain p0-req"
		if len(g) != 1 || len(g[0].Hooks) != 1 || g[0].Hooks[0].Command != want {
			t.Fatalf("%s hooks: %+v, want command %q", ev, g, want)
		}
	}
	r.environ = append(r.environ, "FOREMAN_CALLER=foreman")
	r.stdin = `{"hook_event_name":"PostToolUse","session_id":"x"}`
	r.ok("_drain", "p0-req")
	if r.out.Len() != 0 {
		t.Fatalf("empty mailbox printed %q", r.out.String())
	}
	r.ok("note", "p0-req", "ask 7 of demo-req is waiting")
	r.stdin = `{"hook_event_name":"PostToolUse","session_id":"x"}`
	r.ok("_drain", "p0-req")
	ev, ctx := drainOut(t, r.out.String())
	if ev != "PostToolUse" || !strings.Contains(ctx, "ask 7 of demo-req is waiting") || !strings.Contains(ctx, "from foreman") {
		t.Fatalf("hook context for %q: %q", ev, ctx)
	}
	if left, _ := filepath.Glob(filepath.Join(r.win("p0-req", "mailbox"), "*.note")); len(left) != 0 {
		t.Fatalf("shown note still pending: %v", left)
	}
	r.stdin = `{"hook_event_name":"UserPromptSubmit"}`
	r.ok("_drain", "p0-req")
	if r.out.Len() != 0 {
		t.Fatalf("a note was shown twice: %q", r.out.String())
	}
}

// An idle window is woken through herdr's agent prompt, which runs outside
// the window's sandbox; what it submits points at the mailbox note (D-428).
// test:window-wake-idle (D-428)
func TestWindowWakeIdle(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.tabs = `{"result":{"tabs":[{"label":"p0-req","tab_id":"w1:t4","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p7","tab_id":"w1:t4","agent":"claude"},{"pane_id":"w1:p8","tab_id":"w1:t5","agent":"claude"}]}}`
	if err := Wake(r.environment(), "p0-req"); err != nil {
		t.Fatal(err)
	}
	c := r.herdr("agent", "prompt")
	if len(c) != 4 || c[2] != "w1:p7" || !strings.Contains(c[3], "mailbox") {
		t.Fatalf("agent prompt call: %q", c)
	}
}

// The wake says so when it cannot reach the window, so the caller can tell
// the owner instead (D-428).
// test:window-wake-unreachable (D-428)
func TestWindowWakeUnreachable(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	if err := Wake(r.environment(), "p0-req"); err == nil || r.herdr("agent", "prompt") != nil {
		t.Fatalf("no tab for the window: err %v, calls %v", err, r.herdrCalls)
	}
	r.tabs = `{"result":{"tabs":[{"label":"p0-req","tab_id":"w1:t4","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p7","tab_id":"w1:t4","agent":"claude"}]}}`
	r.promptErr = errors.New("agent_blocked")
	if err := Wake(r.environment(), "p0-req"); err == nil || !strings.Contains(err.Error(), "agent_blocked") {
		t.Fatalf("blocked agent: %v", err)
	}
	if err := Wake(Env{Home: r.home, UserHome: r.user, Environ: r.environ,
		LookPath: func(string) (string, error) { return "", os.ErrNotExist },
		Output:   func(string, ...string) ([]byte, error) { return nil, nil }}, "p0-req"); err == nil {
		t.Fatal("no herdr, no error")
	}
}
