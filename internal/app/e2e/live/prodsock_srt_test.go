package live

import (
	"bytes"
	"context"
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

// prodSrt is a session policy (local_bind chosen), the real foreman binary in
// the run directory, and a ProdSockets socket there (D-337, PR-14). It skips
// without FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR.
type prodSrt struct {
	t      *testing.T
	home   string
	bin    string
	sock   string
	caller atomic.Value // run id the prod hook saw
	l      launch.Launcher
	pol    policy.Policy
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
	hooks := &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		e.caller.Store(r.Run)
		return "listed " + r.Project + " for run:" + r.Run, nil
	}}
	socks := server.NewProdSockets(hooks)
	var err error
	if e.sock, err = socks.Open("r1", run); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { socks.Close("r1") })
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

// prod runs `foreman prod p list` in srt with the given env assignments.
func (e *prodSrt) prod(env ...string) prodRun {
	e.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
	defer cancel()
	var out, errb bytes.Buffer
	argv := append(append([]string{"/usr/bin/env"}, env...), e.bin, "prod", "p", "list")
	ex, err := e.l.Run(ctx, e.pol, argv, launch.IO{Stdout: &out, Stderr: &errb})
	if err != nil {
		e.t.Fatalf("launch: %v", err)
	}
	return prodRun{ex.Code, strings.TrimSpace(out.String()), strings.TrimSpace(errb.String())}
}

// TestProdSessionSocketReachableInSrt: with local_bind on, the real foreman
// CLI inside srt reaches its run's prod.sock and the daemon side sees the run
// as the caller.
func TestProdSessionSocketReachableInSrt(t *testing.T) {
	e := newProdSrt(t, true)
	r := e.prod("FOREMAN_PROD_SOCK=" + e.sock)
	if r.code != 0 || r.stdout != "listed p for run:r1" {
		t.Fatalf("foreman prod in srt = %+v", r)
	}
	if got, _ := e.caller.Load().(string); got != "r1" {
		t.Errorf("hook saw run %q, want r1", got)
	}
}

// TestProdSessionDaemonSocketDeniedInSrt: in the same setup the daemon socket
// under FOREMAN_HOME/db stays out of reach, so the session cannot call prod
// as a window.
func TestProdSessionDaemonSocketDeniedInSrt(t *testing.T) {
	e := newProdSrt(t, true)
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

// TestProdSessionSocketUnreachableWithoutLocalBindInSrt documents the D-337
// limit: a project session without local_bind cannot reach prod.sock.
func TestProdSessionSocketUnreachableWithoutLocalBindInSrt(t *testing.T) {
	e := newProdSrt(t, false)
	r := e.prod("FOREMAN_PROD_SOCK=" + e.sock)
	if r.code == 0 || e.caller.Load() != nil {
		t.Fatalf("prod.sock reachable without local_bind: %+v", r)
	}
	// D-339: the CLI names the session socket, not a daemon that is not running.
	if !strings.HasPrefix(r.stderr, "foreman prod:") || !strings.Contains(r.stderr, "prod socket") ||
		strings.Contains(r.stderr, "daemon is not running") {
		t.Errorf("stderr = %q, want the session socket named", r.stderr)
	}
}
