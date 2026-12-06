package context

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:collect-keeps-failure-note-and-class (D-200): a session that left no
// result keeps the redacted end of its output in the event's Note, and a known
// failure decides the event (credential and too-long prompt hold for the
// owner, the rest stay infra).
func TestCollectKeepsFailureNoteAndClass(t *testing.T) {
	secret := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a"
	cases := []struct {
		name, stderr, stdout string
		raw                  bool
		wantEvent            string
		wantDetail           string // substring
		wantNote             string // substring
	}{
		{"unknown failure keeps stderr", "boom\nsomething odd " + secret, "", false, model.EventInfra, "session exited with code 1", "stderr tail: boom"},
		{"stdout when stderr empty", "", "line1\nlast line", false, model.EventInfra, "session exited with code 1", "stdout tail: line1"},
		{"auth holds for owner", "Invalid API key · Please run /login", "", false, model.EventNeedsAction, "认证失败", "run /login"},
		{"context holds for owner", "", "x\nPrompt is too long", false, model.EventNeedsAction, "过长", "Prompt is too long"},
		{"sandbox is infra", "launcher: operation not permitted", "", false, model.EventInfra, "(sandbox)", "operation not permitted"},
		{"overloaded stays infra", "API Error: 529 overloaded", "", false, model.EventInfra, "(api_overloaded)", "529"},
		{"raw session never holds", "Invalid API key · Please run /login", "", true, model.EventInfra, "session exited with code 1", "run /login"},
	}
	for _, c := range cases {
		dir := t.TempDir()
		for name, body := range map[string]string{"stderr.log": c.stderr, "stdout.log": c.stdout} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		r := Request{RunID: "r1", RunDir: dir}
		exit := &launch.Exit{Code: 1}
		var ev model.Event
		if c.raw {
			_, ev = (Env{Adapter: &claude.Adapter{}}).CollectRaw(r, exit, false, "plan.json")
		} else {
			ev = (Env{Adapter: &claude.Adapter{}}).Collect(r, exit, false).Event
		}
		if ev.Name != c.wantEvent || !strings.Contains(ev.Detail, c.wantDetail) || !strings.Contains(ev.Note, c.wantNote) {
			t.Errorf("%s: got event=%q detail=%q note=%q", c.name, ev.Name, ev.Detail, ev.Note)
		}
		if strings.Contains(ev.Note, secret) {
			t.Errorf("%s: the token is in the note: %q", c.name, ev.Note)
		}
	}
	// The tail is capped.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "stderr.log"), []byte(strings.Repeat("e", 20000)), 0o600); err != nil {
		t.Fatal(err)
	}
	ev := (Env{Adapter: &claude.Adapter{}}).Collect(Request{RunDir: dir}, &launch.Exit{Code: 1}, false).Event
	if len(ev.Note) > model.SessionTailBytes+200 {
		t.Errorf("note is %d bytes", len(ev.Note))
	}
}
