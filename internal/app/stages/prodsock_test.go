package stages

import (
	"context"
	"errors"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// envDump is an adapter whose process writes FOREMAN_PROD_SOCK to a file.
type envDump struct{ out, name string }

func (envDump) Name() string                   { return "envdump" }
func (envDump) Capabilities() api.Capabilities { return api.Capabilities{} }
func (e envDump) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", `printf %s "$` + e.name + `" > ` + e.out}, Timeout: time.Minute}, nil
}
func (envDump) ParseStream(io.Reader) iter.Seq[api.Event] {
	return func(func(api.Event) bool) {}
}

type fakeSocks struct {
	mu     sync.Mutex
	opened map[string]string
	closed []string
	fail   error
}

func (f *fakeSocks) Open(runID, dir string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return "", f.fail
	}
	if f.opened == nil {
		f.opened = map[string]string{}
	}
	p := filepath.Join(dir, "prod.sock")
	f.opened[runID] = p
	return p, nil
}

func (f *fakeSocks) Close(runID string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closed = append(f.closed, runID)
}

func prodSession(t *testing.T, socks ProdSockets) (Session, sched.SessionJob, string) {
	t.Helper()
	short := func() string {
		d, err := os.MkdirTemp(testkit.ShortRoot(), "fmp")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		return d
	}
	runDir := short()
	out := filepath.Join(runDir, "sock.txt")
	s := Session{
		Launcher: launch.Launcher{PassThrough: true},
		Policy: policy.Inputs{DenyWrite: []string{short()}, Path: "/usr/bin",
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"}},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return envDump{out, "FOREMAN_PROD_SOCK"}, nil },
		Finish:     CodeFinish,
		ProdSocks:  socks,
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: runDir, SessionRepo: short()}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	return s, job, out
}

// test:prod-socket-follows-the-session (D-337): Start opens the session's prod
// socket in its run temp dir and hands the path to the process as
// FOREMAN_PROD_SOCK; Collect closes it again. A launch that fails closes it
// too.
func TestProdSocketFollowsTheSession(t *testing.T) {
	t.Parallel()
	f := &fakeSocks{}
	s, job, out := prodSession(t, f)
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	proc := h.(*launch.Handle)
	<-proc.Done()
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	want := f.opened["r1"]
	if want == "" || string(got) != want || !strings.HasSuffix(want, "/prod.sock") {
		t.Errorf("process saw FOREMAN_PROD_SOCK %q, daemon opened %q", got, want)
	}
	if len(f.closed) != 0 {
		t.Errorf("closed %v while the session ran", f.closed)
	}
	if _, err := s.Collect(context.Background(), job, h, false); err != nil {
		t.Fatal(err)
	}
	if len(f.closed) != 1 || f.closed[0] != "r1" {
		t.Errorf("closed = %v after Collect, want [r1]", f.closed)
	}

	// A start that stops before the launch leaves nothing open.
	f2 := &fakeSocks{}
	s2, job2, _ := prodSession(t, f2)
	stop := errors.New("stop")
	if _, err := s2.Start(context.Background(), job2, func() error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("Start = %v", err)
	}
	if len(f2.opened) != 0 && len(f2.closed) != len(f2.opened) {
		t.Errorf("opened %v closed %v after an aborted start", f2.opened, f2.closed)
	}

	// No socket, no variable: the session still starts without prod.
	f3 := &fakeSocks{fail: errors.New("no socket")}
	s3, job3, out3 := prodSession(t, f3)
	h3, err := s3.Start(context.Background(), job3, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h3.(*launch.Handle).Done()
	if b, _ := os.ReadFile(out3); len(b) != 0 {
		t.Errorf("FOREMAN_PROD_SOCK = %q without a socket", b)
	}
}

// unavailableSeen starts the session and returns what its process saw in
// FOREMAN_PROD_UNAVAILABLE.
func unavailableSeen(t *testing.T, s Session, job sched.SessionJob, out string) string {
	t.Helper()
	s.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return envDump{out, "FOREMAN_PROD_UNAVAILABLE"}, nil }
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.(*launch.Handle).Done()
	b, _ := os.ReadFile(out)
	return string(b)
}

// test:prod-session-unavailable-env (D-339): a session that cannot use foreman
// prod is told why, in the environment the CLI reads: the project has
// access.local_bind off (the sandbox hides prod.sock), or the daemon could not
// open the socket. A session that can use it gets no such variable.
func TestProdSessionUnavailableEnv(t *testing.T) {
	t.Parallel()
	s, job, out := prodSession(t, &fakeSocks{})
	if got := unavailableSeen(t, s, job, out); !strings.Contains(got, "access.local_bind is off") {
		t.Errorf("local_bind off: FOREMAN_PROD_UNAVAILABLE = %q", got)
	}

	s, job, out = prodSession(t, &fakeSocks{})
	s.Policy.LocalBind = true
	if got := unavailableSeen(t, s, job, out); got != "" {
		t.Errorf("working socket: FOREMAN_PROD_UNAVAILABLE = %q, want unset", got)
	}

	s, job, out = prodSession(t, &fakeSocks{fail: errors.New("path is 120 bytes, over the 103 limit")})
	s.Policy.LocalBind = true
	if got := unavailableSeen(t, s, job, out); !strings.Contains(got, "could not open") || !strings.Contains(got, "over the 103 limit") {
		t.Errorf("open failed: FOREMAN_PROD_UNAVAILABLE = %q", got)
	}
}
