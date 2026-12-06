package live

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// attachScript opens the System V shared memory segment with key $ARGV[0] and
// reads it, printing "ok" or the error. perl has shmget built in, so no
// compiler is needed.
const attachScript = `my $id = shmget($ARGV[0], 4096, 0600);
if (!defined $id) { print "shmget: $!\n"; exit 1 }
my $buf; if (!shmread($id, $buf, 0, 4)) { print "shmread: $!\n"; exit 1 }
print "ok\n";`

// TestSysvIpcUnderRealSrt (D-313) opens a System V segment, made outside the
// sandbox, from inside the real srt sandbox. It is refused (EPERM) for a
// project without access.sysv_ipc and works for a project with it, which runs
// under the build made by tools/srt-sysv-patch.sh. (Stock srt lets a sandboxed
// process create a segment but not remove or reopen it, so the segment is made
// outside to leave nothing behind.) It skips without both srt builds.
func TestSysvIpcUnderRealSrt(t *testing.T) {
	stock, sysv, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_SRT_SYSV"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if stock == "" || sysv == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT, FOREMAN_TEST_SRT_SYSV and FOREMAN_TEST_NODE_DIR must be set")
	}
	key := strconv.Itoa(0x5f000000 + os.Getpid()%0xffff)
	out, err := exec.Command("/usr/bin/perl", "-e", `my $id = shmget($ARGV[0], 4096, 01000|02000|0600); print defined $id ? $id : "err $!"`, key).Output()
	if err != nil {
		t.Fatalf("create the segment: %v", err)
	}
	id := strings.TrimSpace(string(out))
	if _, err := strconv.Atoi(id); err != nil {
		t.Fatalf("create the segment: %s", id)
	}
	t.Cleanup(func() {
		exec.Command("/usr/bin/perl", "-e", `shmctl($ARGV[0], 0, 0)`, id).Run()
	})
	home := liveHome(t, "fmsv")
	repo, run := filepath.Join(home, "repo"), filepath.Join(home, "run")
	for _, d := range []string{repo, run, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	l, err := launch.Launcher{SrtPath: stock, SrtSysvPath: sysv, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	attach := func(sysvIPC bool) (int, string) {
		pol, err := policy.New(policy.Inputs{
			SessionRepo: repo, RunTmp: run, DenyWrite: []string{filepath.Join(home, "db")},
			SessionGit: policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"},
			Path:       "/usr/bin:/bin", SysvIPC: sysvIPC,
		})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
		defer cancel()
		var out bytes.Buffer
		ex, err := l.Run(ctx, pol, []string{"/usr/bin/perl", "-e", attachScript, key}, launch.IO{Stdout: &out, Stderr: &bytes.Buffer{}})
		if err != nil {
			t.Fatalf("launch: %v", err)
		}
		return ex.Code, strings.TrimSpace(out.String())
	}
	if code, out := attach(false); code == 0 || !strings.Contains(out, "not permitted") {
		t.Errorf("System V segment without access.sysv_ipc: code %d %q, want an Operation not permitted failure", code, out)
	}
	if code, out := attach(true); code != 0 || out != "ok" {
		t.Errorf("System V segment with access.sysv_ipc: code %d %q, want ok", code, out)
	}
}
