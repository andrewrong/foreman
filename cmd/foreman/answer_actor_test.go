package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:foreman-home-from-binary (D-387): without FOREMAN_HOME the home is the
// parent of services/foreman that holds the running binary, also when the
// binary was reached through the current symlink; elsewhere it is an error.
func TestForemanHomeFromBinary(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "fh")
	rel := filepath.Join(home, "services", "foreman", "releases", "abc123", "bin")
	testkit.Mkdir(t, rel)
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rel, "foreman"), raw, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc123"), filepath.Join(home, "services", "foreman", "current")); err != nil {
		t.Fatal(err)
	}
	clitest.WriteWindow(t, home, "p0-req", "req", "p0")

	runBin := func(bin string, args ...string) (string, string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"FOREMAN_TEST_RUN=1", "HOME=" + root, "PATH=" + os.Getenv("PATH")}
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		return o.String(), e.String(), err
	}
	for _, bin := range []string{
		filepath.Join(home, "services", "foreman", "current", "bin", "foreman"),
		filepath.Join(rel, "foreman"),
	} {
		out, errs, err := runBin(bin, "window", "list")
		if err != nil || !strings.Contains(out, "p0-req") {
			t.Errorf("%s: window list = %q (stderr %q, err %v), want the window under the derived home", bin, out, errs, err)
		}
	}
	_, errs, err := runBin(self, "window", "list")
	if err == nil || !strings.Contains(errs, "FOREMAN_HOME") {
		t.Errorf("outside the service layout: err %v, stderr %q, want the FOREMAN_HOME error", err, errs)
	}
}
