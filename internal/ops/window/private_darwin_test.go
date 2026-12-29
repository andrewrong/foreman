package window

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
