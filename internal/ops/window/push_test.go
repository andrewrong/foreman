package window

import (
	"encoding/json"
	"errors"
	"fmt"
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
	r.ok("note", "p0-req", "wake me")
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
	r.ok("note", "p0-req", "wake me")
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

// The hook runs inside the window's sandbox, which cannot write the mailbox
// (only its own session file and a seen marker), so the hook cannot move a note
// to delivered/. A note must still be shown once, and the next start of the
// window, outside the sandbox, files it (D-434).
// test:window-drain-sandbox-shows-once (D-434)
func TestWindowDrainSandboxShowsOnce(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main-w")
	r.ok("note", "main-w", "first note")
	box := r.win("main-w", "mailbox")
	if err := os.Chmod(box, 0o500); err != nil { // the sandbox: no rename out of the mailbox
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(box, 0o700) })

	r.stdin = `{"hook_event_name":"UserPromptSubmit"}`
	r.ok("_drain", "main-w")
	if _, ctx := drainOut(t, r.out.String()); !strings.Contains(ctx, "first note") {
		t.Fatalf("first drain: %q", ctx)
	}
	r.out.Reset()
	r.stdin = `{"hook_event_name":"PostToolUse"}`
	r.ok("_drain", "main-w")
	if r.out.Len() != 0 {
		t.Fatalf("a note was shown twice: %q", r.out.String())
	}

	// A note left later is still shown, once.
	if err := os.Chmod(box, 0o700); err != nil {
		t.Fatal(err)
	}
	r.ok("note", "main-w", "second note")
	if err := os.Chmod(box, 0o500); err != nil {
		t.Fatal(err)
	}
	r.out.Reset()
	r.stdin = `{"hook_event_name":"PostToolUse"}`
	r.ok("_drain", "main-w")
	if _, ctx := drainOut(t, r.out.String()); !strings.Contains(ctx, "second note") || strings.Contains(ctx, "first note") {
		t.Fatalf("third drain: %q", ctx)
	}

	// The next start, outside the sandbox, shows neither again and files both.
	if err := os.Chmod(box, 0o700); err != nil {
		t.Fatal(err)
	}
	r.out.Reset()
	r.ok("_exec", "main-w")
	if p := r.prefixed("--append-system-prompt"); strings.Contains(p, "first note") || strings.Contains(p, "second note") {
		t.Fatalf("start re-showed a shown note: %q", p)
	}
	if left, _ := filepath.Glob(filepath.Join(box, "*.note")); len(left) != 0 {
		t.Fatalf("shown notes not filed: %v", left)
	}
	if done, _ := filepath.Glob(filepath.Join(box, "delivered", "*.note")); len(done) != 2 {
		t.Fatalf("delivered: %v", done)
	}
}

// A wake is a prompt the window must act on, so it is sent only while a note is
// pending: not for an empty mailbox, and not again once the hook showed the note
// (D-455).
// test:window-wake-only-when-pending (D-455)
func TestWindowWakeOnlyWhenPending(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.tabs = `{"result":{"tabs":[{"label":"p0-req","tab_id":"w1:t4","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p7","tab_id":"w1:t4","agent":"claude"}]}}`
	if err := Wake(r.environment(), "p0-req"); err != nil || r.herdr("agent", "prompt") != nil {
		t.Fatalf("empty mailbox: err %v, calls %v", err, r.herdrCalls)
	}
	r.ok("note", "p0-req", "one")
	r.stdin = `{"hook_event_name":"UserPromptSubmit"}`
	r.ok("_drain", "p0-req")
	if err := Wake(r.environment(), "p0-req"); err != nil || r.herdr("agent", "prompt") != nil {
		t.Fatalf("shown note woke the window: err %v, calls %v", err, r.herdrCalls)
	}
	r.ok("note", "p0-req", "two")
	if err := Wake(r.environment(), "p0-req"); err != nil || r.herdr("agent", "prompt") == nil {
		t.Fatalf("pending note did not wake: err %v, calls %v", err, r.herdrCalls)
	}
}

// When the hook cannot record what it shows, it shows nothing and says so in one
// line, instead of failing with a bare file error (D-455).
// test:window-drain-seen-unwritable-says-so (D-455)
func TestWindowDrainSeenUnwritableSaysSo(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main-w")
	r.ok("note", "main-w", "never shown")
	dir := filepath.Dir(r.win("main-w", "x"))
	if err := os.Chmod(dir, 0o500); err != nil { // the seen file cannot be created
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	r.stdin = `{"hook_event_name":"UserPromptSubmit"}`
	if code := r.run("_drain", "main-w"); code == 0 {
		t.Fatal("unrecordable drain exited 0")
	}
	msg := strings.TrimSpace(r.errOut.String())
	if r.out.Len() != 0 || strings.Contains(msg, "\n") || !strings.Contains(msg, "mailbox cannot be marked read") || !strings.Contains(msg, "mailbox.seen") {
		t.Fatalf("stdout %q, stderr %q", r.out.String(), msg)
	}
}

// The profile is rewritten at every open, so a window opened again after the
// generator changed gets the new rules, among them the seen marker (D-455).
// test:window-open-rewrites-stale-profile (D-455)
func TestWindowOpenRewritesStaleProfile(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	prof := r.win("p0-req", profileFile)
	if err := os.WriteFile(prof, []byte(`(allow file-write* (literal "session-only"))`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r.ok("_exec", "p0-req")
	b, err := os.ReadFile(prof)
	if err != nil || !strings.Contains(string(b), `(literal "`+r.win("p0-req", seenFile)+`")`) || strings.Contains(string(b), "session-only") {
		t.Fatalf("profile after open: %v\n%s", err, b)
	}
}

// A wake is sent only on proof that a note is pending: a mailbox the process
// cannot read sends nothing and says so, instead of a stray wake line landing in
// what the owner is typing (D-457).
// test:wake-skips-when-mailbox-unreadable (D-457)
func TestWakeSkipsWhenMailboxUnreadable(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("note", "p0-req", "one")
	r.tabs = `{"result":{"tabs":[{"label":"p0-req","tab_id":"w1:t4","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p7","tab_id":"w1:t4","agent":"claude"}]}}`
	box := r.win("p0-req", "mailbox")
	if err := os.Chmod(box, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(box, 0o700) })
	var logged []string
	e := r.environment()
	e.Logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	if err := Wake(e, "p0-req"); err == nil || r.herdr("agent", "prompt") != nil {
		t.Fatalf("unreadable mailbox: err %v, calls %v", err, r.herdrCalls)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "p0-req") || !strings.Contains(logged[0], "unreadable") {
		t.Fatalf("warning: %q", logged)
	}
	e.Logf = nil
	var errOut strings.Builder
	e.Stderr = &errOut // the CLI has no daemon logger
	if err := Wake(e, "p0-req"); err == nil || !strings.Contains(errOut.String(), "unreadable") {
		t.Fatalf("stderr warning: err %v, %q", err, errOut.String())
	}
}

// Every wake that is sent leaves a line naming the window, the sender and how
// many notes were pending, so a stray one can be traced (D-457).
// test:wake-sent-is-logged (D-457)
func TestWakeSentIsLogged(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("note", "p0-req", "one")
	r.ok("note", "p0-req", "two")
	r.tabs = `{"result":{"tabs":[{"label":"p0-req","tab_id":"w1:t4","workspace_id":"w1"}]}}`
	r.panes = `{"result":{"panes":[{"pane_id":"w1:p7","tab_id":"w1:t4","agent":"claude"}]}}`
	var logged []string
	e := r.environment()
	e.Environ = append(e.Environ, "FOREMAN_CALLER=foreman")
	e.Logf = func(f string, a ...any) { logged = append(logged, fmt.Sprintf(f, a...)) }
	if err := Wake(e, "p0-req"); err != nil || r.herdr("agent", "prompt") == nil {
		t.Fatalf("wake: err %v, calls %v", err, r.herdrCalls)
	}
	if len(logged) != 1 || !strings.Contains(logged[0], "window=p0-req") || !strings.Contains(logged[0], "pending=2") || !strings.Contains(logged[0], "caller=foreman") {
		t.Fatalf("wake log: %q", logged)
	}
}
