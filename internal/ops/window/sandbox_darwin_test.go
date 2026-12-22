package window

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// sandboxed runs a shell script under the requirement window's generated
// profile with the real macOS sandbox. The base allows everything but unix
// sockets, which safehouse's own base refuses too.
func sandboxed(t *testing.T, profile, dir, script string, env ...string) (string, error) {
	t.Helper()
	base := "(version 1)(allow default)(deny network-bind (local unix-socket))(deny network-outbound (remote unix-socket))\n"
	cmd := exec.Command("/usr/bin/sandbox-exec", "-p", base+profile, "/bin/sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + dir,
		"GIT_AUTHOR_NAME=p0", "GIT_AUTHOR_EMAIL=p0@example.invalid",
		"GIT_COMMITTER_NAME=p0", "GIT_COMMITTER_EMAIL=p0@example.invalid"}, env...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// test:window-profile-real-sandbox (D-372, D-373)
func TestWindowProfileRealSandbox(t *testing.T) {
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec cannot run here (already sandboxed?): %v %s", err, out)
	}
	r := newRig(t)
	r.tmpRoot = ramTempRoot()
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
	// Mailboxes are foreman's data under FOREMAN_HOME: a window leaves notes
	// through the daemon, never by writing them (D-421).
	ownBox := filepath.Join(r.home, "windows", "p0-req", "mailbox")
	otherBox := filepath.Join(r.home, "windows", "p1-req", "mailbox")
	r.write(filepath.Join(ownBox, "000001.note"), "from: owner\n\nold\n")
	r.write(filepath.Join(otherBox, "000001.note"), "from: owner\n\nold\n")

	for name, script := range map[string]string{
		"state.md edit":             "echo new > state.md.tmp.12 && mv state.md.tmp.12 " + state,
		"own seen marker (D-434)":   "echo 1 > " + r.win("p0-req", "mailbox.seen"),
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
		"own mailbox note":          "echo bad > " + filepath.Join(ownBox, "000002.note"),
		"own mailbox overwrite":     "echo bad >> " + filepath.Join(ownBox, "000001.note"),
		"other seen marker":         "echo 9 > " + r.win("p1-req", "mailbox.seen"),
		"other mailbox note":        "echo bad > " + filepath.Join(otherBox, "000002.note"),
		"other mailbox overwrite":   "echo bad >> " + filepath.Join(otherBox, "000001.note"),
		"stray file in home":        "echo bad > " + filepath.Join(r.home, "stray"),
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

	// D-374: the project's tests run, in the project directory and in a copy.
	r.write(filepath.Join(r.cwd, "go.mod"), "module p0.invalid/dummy\n\ngo 1.27\n")
	r.write(filepath.Join(r.cwd, "dummy_test.go"), dummyGoTest)
	r.write(filepath.Join(r.cwd, "test_dummy.py"), dummyPyTest)
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"PATH=" + filepath.Dir(goBin) + ":/usr/bin:/bin", "GOTOOLCHAIN=local", "GOPROXY=off", "GOMAXPROCS=2"}
	// What the session gets from foreman: its own caches and temporary directory.
	for _, kv := range r.env {
		if name, v, _ := strings.Cut(kv, "="); name == "TMPDIR" || strings.Contains(v, "foreman-window") {
			env = append(env, kv)
		}
	}
	// safehouse's base lets nothing under the owner's home be read either.
	closed := "(deny file-read* (subpath \"" + resolve(r.user) + "\"))\n" + profile
	for name, script := range map[string]string{
		"go test in the project": "go test .",
		"edit and test a copy": `d=$(mktemp -d "$TMPDIR/copy.XXXXXX") && cp -R . "$d/r" && cd "$d/r" && ` +
			`printf 'package dummy\nimport "testing"\nfunc TestAdded(t *testing.T) { t.Log("added-in-copy") }\n' > added_test.go && go test -v . | grep added-in-copy`,
		"python test in a copy": `d=$(mktemp -d "$TMPDIR/py.XXXXXX") && cp test_dummy.py "$d/" && cd "$d" && python3 -m unittest -q test_dummy`,
	} {
		if out, err := sandboxed(t, closed, r.cwd, script, env...); err != nil {
			t.Errorf("%s fails: %v %s", name, err, out)
		}
	}
	// Another program's socket stays out of reach, also through a link.
	dir, err := os.MkdirTemp(testkit.ShortRoot(), "p0-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "other.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	connect := "/usr/bin/nc -U -w 1 " + sock + " < /dev/null"
	if out, err := exec.Command("/bin/sh", "-c", connect).CombinedOutput(); err != nil {
		t.Fatalf("control: the socket cannot be reached without the sandbox: %v %s", err, out)
	}
	for name, script := range map[string]string{
		"connect a foreign socket":    connect,
		"connect it through a link":   `ln -s ` + sock + ` "$TMPDIR/l" && /usr/bin/nc -U -w 1 "$TMPDIR/l" < /dev/null`,
		"project write after testing": "echo bad >> tracked",
	} {
		if out, err := sandboxed(t, profile, r.cwd, script, env...); err == nil {
			t.Errorf("%s succeeds: %s", name, out)
		}
	}
}

const dummyGoTest = `package dummy

import (
	"net"
	"os"
	"testing"
)

// Unix sockets in t.TempDir and in a hand-made /tmp directory, as many
// projects (foreman among them) do.
func TestSockets(t *testing.T) {
	short, err := os.MkdirTemp("/tmp", "fmd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	for _, dir := range []string{t.TempDir(), short} {
		l, err := net.Listen("unix", dir+"/s")
		if err != nil {
			t.Fatal(err)
		}
		defer l.Close()
		c, err := net.Dial("unix", dir+"/s")
		if err != nil {
			t.Fatal(err)
		}
		c.Close()
	}
}
`

const dummyPyTest = `import tempfile
import unittest


class T(unittest.TestCase):
    def test_temp(self):
        with tempfile.NamedTemporaryFile() as f:
            f.write(b"x")
`

// ramTempRoot is, when the test's own temp directory is on the RAM root (the
// ship gate runs with TMPDIR there), that root: it is the configured tmp_root
// as in production, so the profile has to let the window write temp files in
// it (D-514). "" when the temp directory is under /tmp or /var/folders.
func ramTempRoot() string {
	base := resolve(os.TempDir())
	if strings.HasPrefix(base, "/private/var/folders/") || strings.HasPrefix(base, resolve("/tmp")) {
		return ""
	}
	return base
}

// A requirement window keeps its own old state history in state-archive/: the
// directory exists after open, the role text names its real path, and the
// profile allows writes there and nowhere else beside state.md (D-577).
// test:window-state-archive (D-577)
func TestWindowStateArchive(t *testing.T) {
	r := newRig(t)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	archive := filepath.Join(r.win("p0-req", "state-archive"))
	if st, err := os.Stat(archive); err != nil || !st.IsDir() {
		t.Fatalf("archive dir after open: %v", err)
	}
	prompt := r.flag("--append-system-prompt")
	if !strings.Contains(prompt, filepath.Join(archive, "state-YYYYMMDD.md")) || strings.Contains(prompt, "{archive}") {
		t.Errorf("role prompt does not name the archive path %s:\n%s", archive, prompt)
	}
	profile := r.read(r.prefixed("--append-profile="))
	if !strings.Contains(profile, `(subpath "`+archive+`")`) {
		t.Errorf("profile does not allow writes under %s:\n%s", archive, profile)
	}
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec cannot run here: %v %s", err, out)
	}
	other := r.win("p1-req", "state-archive")
	r.write(filepath.Join(other, "keep"), "x\n")
	for name, script := range map[string]string{
		"archive write": "echo old > " + filepath.Join(archive, "state-20261222.md"),
	} {
		if out, err := sandboxed(t, profile, r.cwd, script); err != nil {
			t.Errorf("%s is refused: %v %s", name, err, out)
		}
	}
	for name, script := range map[string]string{
		"role.md":                "echo bad >> " + r.win("p0-req", "role.md"),
		"sibling window archive": "echo bad > " + filepath.Join(other, "x"),
		"window dir stray file":  "echo bad > " + r.win("p0-req", "stray"),
	} {
		if out, err := sandboxed(t, profile, r.cwd, script); err == nil {
			t.Errorf("%s succeeds: %s", name, out)
		}
	}
}

// A requirement window may write the owner's keychain directory so Claude Code
// can save a refreshed login, and nothing else in the owner's home (D-578).
// test:window-keychain-write (D-578)
func TestWindowKeychainWrite(t *testing.T) {
	if out, err := exec.Command("/usr/bin/sandbox-exec", "-p", "(version 1)(allow default)", "/usr/bin/true").CombinedOutput(); err != nil {
		t.Skipf("sandbox-exec cannot run here: %v %s", err, out)
	}
	r := newRig(t)
	// The owner's home must lie outside the temporary directories the profile
	// opens for writing, or the refusals below prove nothing.
	home, err := os.MkdirTemp("/private/var/tmp", "foreman-keychain-test-")
	if err != nil {
		t.Skipf("no directory outside the temporary ones: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	r.user = resolve(home)
	r.ok("add", "p0-req")
	r.ok("_exec", "p0-req")
	profile := r.read(r.prefixed("--append-profile="))
	user := r.user
	keychains := filepath.Join(user, "Library", "Keychains")
	for _, d := range []string{keychains, filepath.Join(user, "Library", "Other"), filepath.Join(user, ".ssh")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := sandboxed(t, profile, r.cwd, "echo k > "+filepath.Join(keychains, "x.keychain-db")); err != nil {
		t.Errorf("keychain write is refused: %v %s", err, out)
	}
	for name, script := range map[string]string{
		"library sibling": "echo bad > " + filepath.Join(user, "Library", "Other", "x"),
		"home stray file": "echo bad > " + filepath.Join(user, "stray"),
		"ssh dir":         "echo bad > " + filepath.Join(user, ".ssh", "x"),
	} {
		if out, err := sandboxed(t, profile, r.cwd, script); err == nil {
			t.Errorf("%s succeeds: %s", name, out)
		}
	}
}
