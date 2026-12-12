package loop

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// addReqWindow makes a requirement window of project under the daemon's home.
func addReqWindow(t *testing.T, home, id, project string) string {
	t.Helper()
	dir := filepath.Join(home, "windows", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	toml := "kind = \"req\"\ncwd = \"" + t.TempDir() + "\"\nproject = \"" + project + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "mailbox")
}

// TestHandoffReachesRequirementWindow: a requirement-level hand-off (H5) is left
// as a note in the mailbox of the project's requirement window by the running
// daemon, with the cause and the commands; the owner's Telegram gets only the
// one line that points there, no ask (D-414, D-110 2).
func TestHandoffReachesRequirementWindow(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	mailbox := addReqWindow(t, r.cfg.Home, "fs-req", "foreman-sandbox")
	other := addReqWindow(t, r.cfg.Home, "other-req", "someone-else")
	sv := serve(t, r.a, r.cfg, r.clk, app.DefaultTick, nil)
	t.Cleanup(sv.stop)
	<-sv.ticks
	notes, _ := filepath.Glob(filepath.Join(mailbox, "*.note"))
	if len(notes) != 1 {
		t.Fatalf("%d notes in the project's window, want 1", len(notes))
	}
	raw, _ := os.ReadFile(notes[0])
	for _, want := range []string{sampleReq, sampleReason, "foreman continue " + sampleReq, "foreman cancel " + sampleReq} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("window note lacks %q:\n%s", want, raw)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(other, "*.note")); len(left) != 0 {
		t.Errorf("another project's window got the note: %v", left)
	}
	var unsent int
	Query(t, r.a, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'window_note' AND sent_at IS NULL`, &unsent)
	if unsent != 0 {
		t.Errorf("%d window notes still queued", unsent)
	}
	sv.step(app.DefaultTick)
	if again, _ := filepath.Glob(filepath.Join(mailbox, "*.note")); len(again) != 1 {
		t.Errorf("the note was left again on the next tick: %d", len(again))
	}
	for _, m := range r.tg.Sent() {
		if strings.Contains(m.Text, "foreman continue") {
			t.Errorf("Telegram got the window's commands: %s", m.Text)
		}
	}
}

// TestHandoffWithoutRequirementWindowGoesToMainWindow: when the project has no
// requirement window, the note goes to the development window's main_notes so
// that the owner's pointer is not dead (D-414).
func TestHandoffWithoutRequirementWindowGoesToMainWindow(t *testing.T) {
	t.Parallel()
	r := handoffRig(t)
	sv := serve(t, r.a, r.cfg, r.clk, app.DefaultTick, nil)
	t.Cleanup(sv.stop)
	<-sv.ticks
	var text string
	Query(t, r.a, `SELECT text FROM main_notes WHERE text LIKE '%`+sampleReq+`%foreman continue%' ORDER BY id LIMIT 1`, &text)
	if !strings.Contains(text, sampleReq) || !strings.Contains(text, "foreman-sandbox") {
		t.Errorf("main window got no note about the hand-off: %q", text)
	}
}
