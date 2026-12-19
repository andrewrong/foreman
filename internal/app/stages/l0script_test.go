package stages

import (
	"context"
	"io"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/testkit"
)

// shAdapter's session is a shell that runs the script named by the variable,
// the way the prompt tells a coder to, and records what it printed.
type shAdapter struct{ out string }

func (shAdapter) Name() string                   { return "stub" }
func (shAdapter) Capabilities() api.Capabilities { return api.Capabilities{} }
func (a shAdapter) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", `"$FOREMAN_L0_CHECK" >"$0" 2>&1; echo "exit=$?" >>"$0"`, a.out}, Timeout: time.Minute}, nil
}
func (shAdapter) ParseStream(io.Reader) iter.Seq[api.Event] { return func(func(api.Event) bool) {} }

// test:coder-session-runs-l0-script (D-221): a coder session started by the
// stage gets FOREMAN_L0_CHECK, and running it executes the project's L0
// commands in the session repository and reports their failure.
func TestCoderSessionRunsL0Script(t *testing.T) {
	short := func() string {
		d, err := os.MkdirTemp(testkit.ShortRoot(), "fms")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		return d
	}
	runDir, repo := short(), short()
	out := filepath.Join(runDir, "session.out")
	// "foreman l0 run" is this test binary re-run as the script's callback.
	l0bin := filepath.Join(runDir, "foreman")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(l0bin, []byte("#!/bin/sh\nFOREMAN_TEST_AS_L0=1 exec '"+self+"' \"$@\"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	stage := Session{
		Launcher: launch.Launcher{PassThrough: true},
		Policy: policy.Inputs{DenyWrite: []string{short()}, Path: "/usr/bin:/bin",
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"}},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return shAdapter{out: out}, nil },
		Finish:     CodeFinish,
		L0Bin:      l0bin,
		L0:         &stagecheck.ScriptRequest{Commands: [][]string{{"pwd"}, {"sh", "-c", "echo lint-found; exit 7"}}},
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: runDir, SessionRepo: repo}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	h, err := stage.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.Done()
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"lint-found", "FAILED (exit 7)", "exit=1", "full output: " + filepath.Join(runDir, stagecheck.L0CheckLog)} {
		if !strings.Contains(string(got), want) {
			t.Errorf("session output lacks %q:\n%s", want, got)
		}
	}

	if logged, err := os.ReadFile(filepath.Join(runDir, stagecheck.L0CheckLog)); err != nil || !strings.Contains(string(logged), filepath.Base(repo)) {
		t.Errorf("the log lacks the session repository as working directory: %v\n%s", err, logged)
	}

	// A reviewer gets no script.
	stage.NewAdapter = func(api.Role, *gate.Lease) (api.Adapter, error) { return stubAdapter{}, nil }
	var inv api.Invocation
	stage.withL0Script(context.Background(), sched.SessionJob{Role: sched.RoleReviewer, RunDir: runDir, SessionRepo: repo}, &inv)
	if inv.Env != nil {
		t.Errorf("reviewer env = %v", inv.Env)
	}
}

// test:l0-binary-readable-in-session (D-222 ⑥): a coder session's sandbox may
// read the directory of the foreman binary the L0 script calls (resolved past
// symlinks, so it is the release directory and not the link a deploy swaps);
// other roles get nothing.
func TestL0BinaryReadableInSession(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	rel := filepath.Join(root, "releases", "abc", "bin")
	if err := os.MkdirAll(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rel, "foreman"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	cur := filepath.Join(root, "current")
	if err := os.Symlink(filepath.Join(root, "releases", "abc"), cur); err != nil {
		t.Fatal(err)
	}
	s := Session{L0: &stagecheck.ScriptRequest{Commands: [][]string{{"true"}}}, L0Bin: filepath.Join(cur, "bin", "foreman")}
	coder := sched.SessionJob{Role: sched.RoleCoder, SessionRepo: root}
	if got := s.request(coder).ReadPaths; len(got) != 1 || got[0] != rel {
		t.Errorf("coder read paths = %v, want [%s]", got, rel)
	}
	if got := s.request(sched.SessionJob{Role: sched.RoleReviewer, SessionRepo: root}).ReadPaths; got != nil {
		t.Errorf("reviewer read paths = %v", got)
	}
}
