package window

import (
	"os"
	"os/exec"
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

// Under the real sandbox a requirement window reads and writes its own private
// directory and can neither read nor write another window's (D-686).
// test:window-private-docs-real-sandbox (D-686)
func TestWindowPrivateDocsRealSandbox(t *testing.T) {
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec cannot run here: %v %s", err, out)
	}
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("add", "p1-req")
	r.ok("_exec", "p0-req")
	profile := r.read(r.prefixed("--append-profile="))
	own, other := r.win("p0-req", "private"), r.win("p1-req", "private")
	secret := filepath.Join(other, "secret.md")
	r.write(secret, "dummy\n")
	tmp := resolve(t.TempDir())

	doc := filepath.Join(own, "a.md")
	for _, script := range []string{
		"echo note > " + doc,
		"cat " + doc,
		"mkdir " + filepath.Join(own, "old") + " && mv " + doc + " " + filepath.Join(own, "old", "a.md"),
		// As before D-686: the other window files stay readable.
		"cat " + r.win("p1-req", "state.md"),
	} {
		if out, err := sandboxed(t, profile, r.cwd, script); err != nil {
			t.Errorf("refused: %s: %v %s", script, err, out)
		}
	}
	for _, script := range []string{
		"cat " + secret,
		"ls " + other,
		"echo bad >> " + secret,
		"echo bad > " + filepath.Join(other, "new.md"),
		"rm " + secret,
		"cp " + secret + " " + filepath.Join(tmp, "copy"),
		"ln " + secret + " " + filepath.Join(tmp, "hard") + " && cat " + filepath.Join(tmp, "hard"),
		"ln -s " + secret + " " + filepath.Join(tmp, "soft") + " && cat " + filepath.Join(tmp, "soft"),
	} {
		if out, err := sandboxed(t, profile, r.cwd, script); err == nil || strings.Contains(out, "dummy") {
			t.Errorf("succeeds: %s: %v %s", script, err, out)
		}
	}
	if got := r.read(secret); got != "dummy\n" {
		t.Errorf("other private file = %q", got)
	}
}
