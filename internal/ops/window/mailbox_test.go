package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A note left for a window that is not running reaches its prompt on the next
// start, fresh or -c, once and in the order it was left; main gets its notes
// the same way (D-387).
// test:window-note-delivered-at-next-start (D-387)
func TestWindowNoteDeliveredAtNextStart(t *testing.T) {
	r := newRig(t)
	const session = "0a1b2c3d-0000-4000-8000-0123456789ab"
	r.environ = append(r.environ, "FOREMAN_CALLER=owner-main")
	for _, id := range []string{"p0-req", "main"} {
		r.ok("add", id)
		r.write(r.win(id, "session"), session+"\n")
		r.ok("note", id, "use the new table name")
		r.ok("note", id, "then rerun check")
		if !strings.Contains(r.out.String(), id) {
			t.Errorf("note output does not name the window: %q", r.out.String())
		}
		r.ok("_exec", id, "-c")
		prompt := r.flag("--append-system-prompt")
		first, second := strings.Index(prompt, "use the new table name"), strings.Index(prompt, "then rerun check")
		if first < 0 || second < first || !strings.Contains(prompt, "owner-main") {
			t.Errorf("%s: pending notes not delivered in order with their sender:\n%s", id, prompt)
		}
		r.ok("_exec", id)
		if p := r.flag("--append-system-prompt"); strings.Contains(p, "use the new table name") || strings.Contains(p, "Mailbox") {
			t.Errorf("%s: delivered notes came again:\n%s", id, p)
		}
		if left, _ := filepath.Glob(filepath.Join(r.win(id, "mailbox"), "*.note")); len(left) != 0 {
			t.Errorf("%s: pending files left: %v", id, left)
		}
	}
}

// `note <id> -` reads the text from stdin; refusals leave nothing behind.
// test:window-note-input (D-387)
func TestWindowNoteInput(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.stdin = "from stdin\nsecond line\n"
	r.ok("note", "p0-req", "-")
	r.ok("_exec", "p0-req")
	if p := r.flag("--append-system-prompt"); !strings.Contains(p, "from stdin\nsecond line") {
		t.Errorf("stdin text not delivered:\n%s", p)
	}
	r.stdin = " \n"
	for _, args := range [][]string{{"note", "nope", "x"}, {"note", "p0-req", "-"}, {"note", "p0-req", " "}, {"note", "p0-req"}, {"note", "../x", "x"}} {
		if r.run(args...) == 0 {
			t.Errorf("%v succeeded", args)
		}
	}
	if _, err := os.Stat(r.win("nope", "mailbox")); err == nil {
		t.Error("a mailbox was made for a window that does not exist")
	}
}

// `window list` shows how many notes wait for each window.
// test:window-list-shows-pending-notes (D-387)
func TestWindowListShowsPendingNotes(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.ok("note", "p0-req", "a")
	r.ok("note", "p0-req", "b")
	r.ok("list")
	for _, line := range strings.Split(strings.TrimSpace(r.out.String()), "\n") {
		want := map[string]string{"main": "留言 0", "p0-req": "留言 2"}[strings.Fields(line)[0]]
		if !strings.Contains(line, want) {
			t.Errorf("list row %q lacks %q", line, want)
		}
	}
	r.ok("_exec", "p0-req")
	r.ok("list")
	if strings.Contains(r.out.String(), "留言 2") {
		t.Errorf("delivered notes still counted:\n%s", r.out.String())
	}
}

// A note for a project reaches every requirement window of that project and
// no other window (D-387).
// test:window-note-for-project (D-387)
func TestWindowNoteForProject(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req", "--project", "optdesk")
	r.ok("add", "p1-req", "--project", "other")
	r.ok("add", "main", "--project", "optdesk")
	env := Env{Home: r.home, Environ: []string{"FOREMAN_CALLER=owner-main"}}
	ids, err := LeaveForProject(env, "optdesk", "ask answered for you")
	if err != nil || len(ids) != 1 || ids[0] != "p0-req" {
		t.Fatalf("LeaveForProject = %v, %v", ids, err)
	}
	r.ok("_exec", "p0-req")
	if !strings.Contains(r.flag("--append-system-prompt"), "ask answered for you") {
		t.Error("the project's window did not get the note")
	}
	r.ok("_exec", "p1-req")
	if strings.Contains(r.flag("--append-system-prompt"), "ask answered for you") {
		t.Error("another project's window got the note")
	}
	if ids, err := LeaveForProject(env, "unknown", "x"); err != nil || len(ids) != 0 {
		t.Errorf("no window: %v, %v", ids, err)
	}
}
