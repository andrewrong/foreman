package policy_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:sandbox-goflags-no-vcs (D-694): a Go build of a git checkout under the
// sandbox's GOFLAGS does not ask git for a stamp, whose stat cache write into
// the read-only module cache was reported as "operation not permitted".
func TestSandboxGoflagsNoVcs(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"go.mod": "module m\n\ngo 1.22\n", "main.go": "package main\n\nfunc main() {}\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	bin := filepath.Join(t.TempDir(), "m")
	for _, argv := range [][]string{{"git", "init", "-q"}, {"git", "add", "."},
		{"git", "-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-qm", "c"}, {"go", "build", "-o", bin, "."}} {
		cmd := exec.Command(argv[0], argv[1:]...)
		cmd.Dir, cmd.Env = dir, append(os.Environ(), "GOFLAGS="+policy.DefaultGoFlags, "GOWORK=off")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %v\n%s", argv, err, out)
		}
	}
	out, err := exec.Command("go", "version", "-m", bin).Output()
	if err != nil || strings.Contains(string(out), "vcs.revision") {
		t.Errorf("err %v, the binary carries a VCS stamp:\n%s", err, out)
	}
}
