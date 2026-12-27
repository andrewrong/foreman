package probe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// connectScript tries every host:port it is given and prints "host:port ok|no";
// then it listens itself and connects to its own listener.
const connectScript = `
import socket, sys
for a in sys.argv[1:]:
    h, p = a.rsplit('|', 1)
    try:
        socket.create_connection((h, int(p)), timeout=5).close()
        print(a, "ok")
    except OSError:
        print(a, "no")
s = socket.socket()
s.bind(("127.0.0.1", 0))
s.listen(8)
socket.create_connection(s.getsockname(), timeout=5).close()
print("own ok")
`

func realLoopbackLauncher(t *testing.T, localBind bool) (launch.Launcher, policy.Policy) {
	t.Helper()
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	node := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only")
	}
	l, err := (launch.Launcher{SrtPath: srt, NodeDir: node}).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmlo")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	mustMkdir(t, root+"/repo", root+"/run", root+"/home")
	pol, err := policy.New(policy.Inputs{
		SessionRepo: root + "/repo", RunTmp: root + "/run", ForemanHome: root + "/home", Path: "/usr/bin:/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"},
		LocalBind:  localBind,
	})
	if err != nil {
		t.Fatal(err)
	}
	return l, pol
}

func runSandboxed(t *testing.T, l launch.Launcher, pol policy.Policy, argv ...string) (int, string, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
	defer cancel()
	var out, errb bytes.Buffer
	ex, err := l.Run(ctx, pol, argv, launch.IO{Stdout: &out, Stderr: &errb, NoGoCache: true})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	return ex.Code, out.String(), errb.String()
}

func lanIP() string {
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	return ""
}

// D-650: under a real srt, a local_bind sandbox reaches no port that was
// listening when its command started (by any address, or through the srt
// proxy), and still reaches a listener of its own.
func TestSandboxLoopbackLivePortsDenied(t *testing.T) {
	l, pol := realLoopbackLauncher(t, true)
	var hits atomic.Int32
	ln, err := net.Listen("tcp", ":0") // our own stand-in for a live service
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		io.WriteString(w, "live")
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	port := ln.Addr().(*net.TCPAddr).Port
	// A configured live port with nothing listening at the snapshot.
	later, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	knownPort := later.Addr().(*net.TCPAddr).Port
	later.Close()
	l.KnownPorts = func() ([]int, error) { return []int{knownPort}, nil }
	var targets []string
	for _, h := range []string{"127.0.0.1", "localhost", "::1", "0.0.0.0", lanIP()} {
		if h != "" {
			targets = append(targets, fmt.Sprintf("%s|%d", h, port))
		}
	}
	python := "/usr/bin/python3"
	code, out, errs := runSandboxed(t, l, pol, append([]string{python, "-c", connectScript}, targets...)...)
	if code != 0 || !strings.Contains(out, "own ok") {
		t.Fatalf("own listener not reachable: code %d\n%s\n%s", code, out, errs)
	}
	for _, a := range targets {
		if !strings.Contains(out, a+" no\n") {
			t.Errorf("live service reachable at %s:\n%s", a, out)
		}
	}
	for _, h := range []string{"127.0.0.1", "localhost"} {
		_, out, _ := runSandboxed(t, l, pol, "/usr/bin/curl", "-sS", "--max-time", "5", "-o", "/dev/null", "-w", "%{http_code}", fmt.Sprintf("http://%s:%d/", h, port))
		t.Logf("curl with the sandbox env to %s: %q", h, out)
		_, out, _ = runSandboxed(t, l, pol, "/bin/sh", "-c", fmt.Sprintf(`curl -sS --max-time 5 --noproxy '' -x "$HTTP_PROXY" http://%s:%d/`, h, port))
		if strings.Contains(out, "live") {
			t.Errorf("live service reachable through the srt proxy at %s: %q", h, out)
		}
	}
	if n := hits.Load(); n != 0 {
		t.Errorf("live service got %d requests", n)
	}
	// A known port that opens after the snapshot stays denied: the listener
	// here is the sandbox's own, and even that one is refused.
	_, out, errs = runSandboxed(t, l, pol, python, "-c", knownScript, strconv.Itoa(knownPort))
	if !strings.Contains(out, "known no") {
		t.Errorf("known live port %d not denied:\n%s\n%s", knownPort, out, errs)
	}
}

const knownScript = `
import socket, sys
p = int(sys.argv[1])
s = socket.socket()
s.bind(("127.0.0.1", p))
s.listen(8)
try:
    socket.create_connection(("127.0.0.1", p), timeout=5).close()
    print("known ok")
except OSError:
    print("known no")
`

// D-650: srt changing shape means no sandbox, never an unrestricted one.
func TestSrtPatchRefusesUnknownFormat(t *testing.T) {
	node := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	if runtime.GOOS != "darwin" {
		t.Skip("seatbelt only")
	}
	_, pol := realLoopbackLauncher(t, true)
	const anchor = `profile.push('(allow network-outbound (remote ip "localhost:*"))');`
	const cli = `import { spawn } from 'child_process';
import { build } from './sandbox/macos-sandbox-utils.js';
spawn('echo sandbox-exec ' + JSON.stringify(build()), { shell: true, stdio: 'inherit' });
`
	for name, tc := range map[string]struct {
		utils string
		ok    bool
	}{
		"as expected":      {"export function build() { const profile = []; " + anchor + " return profile.join(); }", true},
		"anchor gone":      {"export function build() { return 'x'; }", false},
		"anchor twice":     {"export function build() { const profile = []; " + anchor + anchor + " return profile.join(); }", false},
		"block never runs": {"export function build() { const profile = []; if (0) { " + anchor + " } return 'x'; }", false},
	} {
		dir := t.TempDir()
		mustMkdir(t, filepath.Join(dir, "sandbox"))
		mustWrite(t, filepath.Join(dir, "cli.js"), cli)
		mustWrite(t, filepath.Join(dir, "package.json"), `{"type":"module"}`)
		mustWrite(t, filepath.Join(dir, "sandbox/macos-sandbox-utils.js"), tc.utils)
		var out bytes.Buffer
		fr := &captureRunner{}
		l := launch.Launcher{SrtPath: filepath.Join(dir, "cli.js"), NodeDir: node, Runner: fr,
			Listening: func(context.Context) ([]int, error) { return []int{1234}, nil }}
		if _, err := l.Run(context.Background(), pol, []string{"true"}, launch.IO{NoGoCache: true}); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(fr.spec.Path, fr.spec.Args...)
		cmd.Stdout = &out
		err := cmd.Run()
		if tc.ok != (err == nil) || tc.ok != strings.Contains(out.String(), `localhost:1234`) {
			t.Errorf("%s: err %v, output %q", name, err, out.String())
		}
	}
}

type captureRunner struct{ spec launch.Spec }

func (r *captureRunner) Start(_ context.Context, s launch.Spec) (launch.Process, error) {
	r.spec = s
	return doneProc{}, nil
}

type doneProc struct{}

func (doneProc) Pid() int                   { return 1 }
func (doneProc) Wait() (launch.Exit, error) { return launch.Exit{}, nil }
func (doneProc) Kill() error                { return nil }

// D-650: the shared log and old data directories are not readable, and the
// toolchain still works.
func TestSandboxLogDirsDenied(t *testing.T) {
	l, pol := realLoopbackLauncher(t, false)
	for _, d := range []string{"/private/var/log", "/Library/Logs", "/opt/homebrew/var"} {
		if _, err := os.ReadDir(d); err != nil {
			continue
		}
		if code, out, _ := runSandboxed(t, l, pol, "/bin/ls", d); code == 0 {
			t.Errorf("%s listable: %.200q", d, out)
		}
	}
	for _, argv := range [][]string{{"/usr/bin/git", "--version"}, {"/usr/bin/python3", "-c", "print(1)"}, {"/bin/sh", "-c", "ls /usr/bin/git"}} {
		if code, out, errs := runSandboxed(t, l, pol, argv...); code != 0 {
			t.Errorf("%v: code %d %s %s", argv, code, out, errs)
		}
	}
}
