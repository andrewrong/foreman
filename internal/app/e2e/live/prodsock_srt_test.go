package live

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// prodSrt is a session policy with the real foreman binary in
// the run directory. It skips without FOREMAN_TEST_SRT and
// FOREMAN_TEST_NODE_DIR.
type prodSrt struct {
	t    *testing.T
	home string
	bin  string
	l    launch.Launcher
	pol  policy.Policy
}

func newProdSrt(t *testing.T, localBind bool) *prodSrt {
	t.Helper()
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	e := &prodSrt{t: t, home: liveHome(t, "fmps")}
	repo, run := filepath.Join(e.home, "repo"), filepath.Join(e.home, "run")
	for _, d := range []string{repo, run, filepath.Join(e.home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	e.bin = filepath.Join(run, "foreman")
	if out, err := exec.Command("go", "build", "-o", e.bin, "github.com/andrewrong/foreman/cmd/foreman").CombinedOutput(); err != nil {
		t.Fatalf("build foreman: %v\n%s", err, out)
	}
	var err error
	if e.l, err = (launch.Launcher{SrtPath: srt, NodeDir: node}).Resolve(); err != nil {
		t.Fatal(err)
	}
	e.pol, err = policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run, DenyWrite: []string{filepath.Join(e.home, "db")},
		SessionGit: policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"},
		Path:       "/usr/bin:/bin", LocalBind: localBind,
	})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

type prodRun struct {
	code           int
	stdout, stderr string
}

// prod runs `foreman prod p list` in srt with the given env assignments and
// without the session marker, so that only the sandbox stands in the way.
func (e *prodSrt) prod(env ...string) prodRun {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
	defer cancel()
	var out, errb bytes.Buffer
	argv := append([]string{"/usr/bin/env", "-u", policy.SessionEnv}, env...)
	argv = append(argv, e.bin, "prod", "p", "list")
	ex, err := e.l.Run(ctx, e.pol, argv, launch.IO{Stdout: &out, Stderr: &errb})
	if err != nil {
		e.t.Fatalf("launch: %v", err)
	}
	return prodRun{ex.Code, strings.TrimSpace(out.String()), strings.TrimSpace(errb.String())}
}

// TestProdSessionDaemonSocketDeniedInSrt: the daemon socket under
// FOREMAN_HOME/db is out of reach of a session, so it cannot call prod as a
// window (D-648), whether or not the project turns local_bind on.
func TestProdSessionDaemonSocketDeniedInSrt(t *testing.T) {
	for _, localBind := range []bool{false, true} {
		t.Run(fmt.Sprintf("local_bind=%t", localBind), func(t *testing.T) {
			daemonSocketDenied(t, newProdSrt(t, localBind))
		})
	}
}

func daemonSocketDenied(t *testing.T, e *prodSrt) {
	t.Helper()
	var hits atomic.Int32
	path := server.SocketPath(e.home)
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		http.Error(w, "daemon", http.StatusTeapot)
	})}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close(); wg.Wait() })
	// Positive control: outside srt the same call reaches the listener, so a
	// refusal below is the sandbox and not a broken socket.
	ctl := exec.Command(e.bin, "prod", "p", "list")
	ctl.Env = []string{"FOREMAN_HOME=" + e.home, "FOREMAN_CALLER=window"}
	_, _ = ctl.CombinedOutput()
	if hits.Swap(0) == 0 {
		t.Fatal("control: listener not reached from outside srt")
	}
	r := e.prod("FOREMAN_HOME="+e.home, "FOREMAN_CALLER=attacker")
	if r.code == 0 || hits.Load() != 0 {
		t.Fatalf("daemon socket reachable from srt: %+v, hits=%d", r, hits.Load())
	}
	if !strings.HasPrefix(r.stderr, "foreman prod:") {
		t.Errorf("stderr = %q, want a foreman prod error", r.stderr)
	}
}
