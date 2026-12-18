package window

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// session registers a claude session the way claude does, and with listening
// opens its message socket. The socket is under /tmp: its path must be short.
func (r *rig) session(file, name string, listening bool) {
	r.t.Helper()
	dir, err := os.MkdirTemp(testkit.ShortRoot(), "fmw")
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	if listening {
		l, err := net.Listen("unix", sock)
		if err != nil {
			r.t.Fatal(err)
		}
		r.t.Cleanup(func() { _ = l.Close() })
	}
	r.write(filepath.Join(r.user, ".claude", "sessions", file),
		`{"name":"`+name+`","status":"idle","messagingSocketPath":"`+sock+`"}`)
}

// Inside a requirement window's sandbox `claude agents --json` leaves out every
// other interactive session, so a session that takes messages counts as running
// whatever it says.
// test:window-live-from-session-registry (D-375)
func TestWindowLiveFromSessionRegistry(t *testing.T) {
	r := newRig(t)
	r.ok("add", "main")
	r.ok("add", "p0-req")
	r.session("1.json", "foreman-main", true)
	r.session("2.json", "p0-req", false) // left behind by a session that ended
	r.write(filepath.Join(r.user, ".claude", "sessions", "3.json"), "{half")

	r.ok("list")
	lines := strings.Split(strings.TrimSpace(r.out.String()), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "运行中(idle)") || !strings.Contains(lines[1], "未运行") {
		t.Fatalf("list:\n%s", r.out.String())
	}
	if r.run("_exec", "main") == 0 || r.argv != nil {
		t.Fatalf("a second main window started: %q", r.argv)
	}

	// A registry that cannot be read says nothing about who is running.
	sessions := filepath.Join(r.user, ".claude", "sessions")
	if err := os.Chmod(sessions, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sessions, 0o700) })
	r.ok("list")
	if strings.Contains(r.out.String(), "未运行") || !strings.Contains(r.out.String(), "未知") {
		t.Errorf("list with an unreadable registry:\n%s", r.out.String())
	}
}
