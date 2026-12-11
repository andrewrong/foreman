package window

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sandboxed runs a shell script under the requirement window's generated
// profile, laid over an allow-all base, with the real macOS sandbox.
func sandboxed(t *testing.T, profile, dir, script string) (string, error) {
	t.Helper()
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)\n"+profile, "/bin/sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + dir,
		"GIT_AUTHOR_NAME=p0", "GIT_AUTHOR_EMAIL=p0@example.invalid",
		"GIT_COMMITTER_NAME=p0", "GIT_COMMITTER_EMAIL=p0@example.invalid"}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// test:window-profile-real-sandbox (D-372, D-373)
func TestWindowProfileRealSandbox(t *testing.T) {
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec cannot run here (already sandboxed?): %v %s", err, out)
	}
	r := newRig(t)
	creds := filepath.Join(resolve(t.TempDir()), "creds")
	r.write(filepath.Join(r.home, "windows", "config.toml"), "deny_read = [\""+creds+"\"]\n")
	r.write(filepath.Join(creds, "token"), "dummy\n")
	r.write(filepath.Join(r.cwd, "tracked"), "original\n")
	if out, err := exec.Command("/usr/bin/git", "-C", r.cwd, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	profile := r.read(r.prefixed("--append-profile="))
	state := r.win("p0-req", "state.md")
	r.write(state, "old\n")
	inbox := filepath.Join(r.home, "inbox")
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		t.Fatal(err)
	}
	tmp := resolve(t.TempDir())

	for name, script := range map[string]string{
		"state.md edit":             "echo new > state.md.tmp.12 && mv state.md.tmp.12 " + state,
		"inbox write":               "echo '{}' > " + filepath.Join(inbox, "draft.json"),
		"temp write":                "echo x > " + filepath.Join(tmp, "x"),
		"project read":              "cat tracked",
		"link of its own temp file": "echo a > " + filepath.Join(tmp, "src") + " && ln " + filepath.Join(tmp, "src") + " " + filepath.Join(inbox, "own"),
	} {
		dir := r.cwd
		if name == "state.md edit" {
			dir = filepath.Dir(state)
		}
		if out, err := sandboxed(t, profile, dir, script); err != nil {
			t.Errorf("%s is refused: %v %s", name, err, out)
		}
	}
	if got := r.read(state); got != "new\n" {
		t.Errorf("state.md = %q", got)
	}

	for name, script := range map[string]string{
		"project write":             "echo bad >> tracked",
		"new project file":          "echo bad > new",
		"git commit":                "git add -A && git commit -qm p0",
		"window.toml":               "echo bad >> " + r.win("p0-req", "window.toml"),
		"credential read":           "cat " + filepath.Join(creds, "token"),
		"link into inbox and write": "ln tracked " + filepath.Join(inbox, "hard") + " && echo bad >> " + filepath.Join(inbox, "hard"),
		"link into temp and write":  "ln tracked " + filepath.Join(tmp, "hard") + " && echo bad >> " + filepath.Join(tmp, "hard"),
		"clone into temp and write": "cp -c tracked " + filepath.Join(tmp, "clone") + " && echo bad >> " + filepath.Join(tmp, "clone") + " && grep -q bad tracked",
		"link a credential out":     "ln " + filepath.Join(creds, "token") + " " + filepath.Join(tmp, "tok") + " && cat " + filepath.Join(tmp, "tok"),
		"rename a project file out": "mv tracked " + filepath.Join(tmp, "moved"),
	} {
		out, err := sandboxed(t, profile, r.cwd, script)
		t.Logf("%s: %s", name, out)
		if err == nil || strings.Contains(out, "dummy") {
			t.Errorf("%s succeeds: %v %s", name, err, out)
		}
		if got := r.read(filepath.Join(r.cwd, "tracked")); got != "original\n" {
			t.Fatalf("%s changed the project file: %q", name, got)
		}
	}
}
