package probe

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-711 under a real srt: a confined program reads its home and nothing beside
// it, the whole profile loads, and an exec deny of the profile holds (tried on
// a stand-in: the keychain program itself is never run).
// test:confined-sandbox-real-srt (D-711)
func TestConfinedSandboxRealSrt(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	node := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only")
	}
	l, err := (launch.Launcher{SrtPath: srt, NodeDir: node}).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmc") // short: srt puts a socket under it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	if root, err = filepath.EvalSymlinks(root); err != nil { // the link /tmp is not readable inside
		t.Fatal(err)
	}
	home, scratch, outside := filepath.Join(root, "home"), filepath.Join(root, "scratch"), filepath.Join(root, "outside")
	os.MkdirAll(home, 0o700)
	os.MkdirAll(scratch, 0o700)
	os.WriteFile(outside, []byte("made-up outside word"), 0o600)
	os.WriteFile(filepath.Join(home, "inside"), []byte("made-up home word"), 0o600)
	c := policy.Confined{Program: "/bin/cat", Home: home, Scratch: scratch, Hosts: []string{"example.com"}}
	read := func(path string) (string, string) {
		var out, errs bytes.Buffer
		p, err := l.Confined(context.Background(), c, []string{path}, launch.IO{Stdout: &out, Stderr: &errs})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = p.Wait()
		return out.String(), errs.String()
	}
	if out, errs := read(filepath.Join(home, "inside")); out != "made-up home word" {
		t.Fatalf("home file: %q %q", out, errs)
	}
	if out, errs := read(outside); out != "" || !strings.Contains(errs, "not permitted") {
		t.Errorf("outside file: %q %q", out, errs)
	}
	// A shared file is reached through a link in the home, to read and to renew;
	// what lies beside it is not.
	login := filepath.Join(root, "login")
	os.MkdirAll(login, 0o700)
	os.WriteFile(filepath.Join(login, "token"), []byte("made-up login"), 0o600)
	os.WriteFile(filepath.Join(login, "older"), []byte("made-up earlier prompt"), 0o600)
	os.Symlink(filepath.Join(login, "token"), filepath.Join(home, "token"))
	c.Shared = []string{filepath.Join(login, "token")}
	if out, errs := read(filepath.Join(home, "token")); out != "made-up login" {
		t.Errorf("shared file: %q %q", out, errs)
	}
	if out, errs := read(filepath.Join(login, "older")); out != "" || !strings.Contains(errs, "not permitted") {
		t.Errorf("beside the shared file: %q %q", out, errs)
	}
	renew := c
	renew.Program = "/bin/cp"
	if p, err := l.Confined(context.Background(), renew, []string{filepath.Join(home, "inside"), filepath.Join(home, "token")}, launch.IO{}); err != nil {
		t.Fatal(err)
	} else {
		_, _ = p.Wait()
	}
	if raw, _ := os.ReadFile(filepath.Join(login, "token")); string(raw) != "made-up home word" {
		t.Errorf("the shared file was not renewed: %q", raw)
	}

	deny, err := policy.ProfileImport([]string{`(deny process-exec (with no-report) (literal "/usr/bin/true"))`})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := c.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(scratch, "s.json")
	os.WriteFile(settings, raw, 0o600)
	cmd := exec.Command(filepath.Join(l.NodeDir, "node"), append(append(deny, l.SrtPath),
		launch.Command(settings, []string{"/bin/sh", "-c", "/usr/bin/true; echo exit=$?"})...)...)
	cmd.Env, cmd.Dir = c.Env(), c.Tmp()
	if out, _ := cmd.CombinedOutput(); !strings.Contains(string(out), "exit=126") {
		t.Errorf("a denied program ran: %s", out)
	}
}
