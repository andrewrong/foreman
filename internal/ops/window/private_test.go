package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A requirement window has a private directory for the project's private
// documents: made at add, remade at open, named in its prompt, and never
// touched by the window's own clean-up (D-686).
// test:window-private-docs (D-686)
func TestWindowPrivateDocs(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	private := r.win("p0-req", "private")
	mode := func() {
		t.Helper()
		if st, err := os.Stat(private); err != nil || !st.IsDir() || st.Mode().Perm() != 0o700 {
			t.Fatalf("private dir: %v %v", st, err)
		}
	}
	mode()
	// A window added before D-686 gets it when it is opened.
	if err := os.Remove(private); err != nil {
		t.Fatal(err)
	}
	r.ok("_exec", "p0-req")
	mode()
	prompt := r.flag("--append-system-prompt")
	for _, want := range []string{private, "private documents", "Never copy", "pull request"} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, prompt)
		}
	}

	// Mail delivery and its sweep, reopening and a repeated add keep the files.
	doc := filepath.Join(private, "notes.md")
	r.write(doc, "old design\n")
	r.write(r.win("p0-req", "mailbox/delivered/000001.note"), "from: owner\n\nold\n")
	r.write(r.win("p0-req", "mailbox/000002.note"), "from: owner\n\nhello\n")
	r.ok("_exec", "p0-req")
	r.ok("_exec", "p0-req")
	if r.run("add", "p0-req") == 0 {
		t.Error("add replaced an existing window")
	}
	if got := r.read(doc); got != "old design\n" {
		t.Errorf("private file = %q", got)
	}

	// The development window has none and is told of none.
	r.ok("add", "main", "--cwd", r.cwd)
	r.ok("_exec", "main")
	if _, err := os.Stat(r.win("main", "private")); err == nil {
		t.Error("the development window got a private directory")
	}
	if p := r.flag("--append-system-prompt"); strings.Contains(p, "private documents") || strings.Contains(p, "{private}") {
		t.Errorf("development prompt:\n%s", p)
	}
}
