package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// sockTest is a project test of the optdesk kind: it binds a unix socket in
// t.TempDir() (TMPDIR/TestName<rand>/001) under a long file name.
const sockTest = `package sum

import (
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestSock(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("unix", filepath.Join(t.TempDir(), strings.Repeat("s", 40)+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	l.Close()
}
`

// D-102: L0 gets a short TMPDIR, so a project test can bind a unix socket under
// t.TempDir() even when the run directory is as long as srt allows; the
// directory is gone when the Run ends.
func TestL0ShortTmpdir(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sock_test.go": sockTest})
	r := w.req()
	// A run directory at the 70-byte RunTmp limit: with TMPDIR inside it the
	// socket path would exceed the 104 bytes of macOS.
	realRoot, err := filepath.EvalSymlinks(w.root)
	if err != nil {
		t.Fatal(err)
	}
	r.RunDir = filepath.Join(realRoot, strings.Repeat("d", 70-len(realRoot)-len("//r1")), "r1")
	seen := filepath.Join(w.root, "tmpdir-seen")
	r.Commands = [][]string{
		{"sh", "-c", `printf '%s %s' "$TMPDIR" "$pnpm_config_verify_deps_before_run" > "$1" && test -d "$TMPDIR" && touch "$TMPDIR/probe"`, "sh", seen},
		{"go", "test", "./..."},
	}
	checkWant(t, w.env, r, model.EventCheckPass)
	tmp, pnpmVerify, _ := strings.Cut(testkit.ReadFile(t, seen), " ") // D-562: the command also gets pnpm 12 told not to install before exec
	root, err := launch.ShortTmpRoot()
	if err != nil {
		t.Fatal(err)
	}
	if len(tmp) > policy.MaxShortTmpLen || filepath.Dir(tmp) != root || !strings.HasPrefix(filepath.Base(tmp), "fm-"+filepath.Base(r.RunDir)+"-") || pnpmVerify != "false" {
		t.Errorf("TMPDIR %q (%d bytes): want fm-<run id>-<tag> directly under %s within %d bytes; pnpm_config_verify_deps_before_run %q, want false", tmp, len(tmp), root, policy.MaxShortTmpLen, pnpmVerify)
	}
	if _, err := os.Lstat(tmp); !os.IsNotExist(err) {
		t.Errorf("TMPDIR %s still exists after the Run (err %v)", tmp, err)
	}
}
