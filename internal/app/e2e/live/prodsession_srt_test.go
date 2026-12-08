package live

import (
	"context"
	"io"
	"iter"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/stages"
	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// scriptAdapter is a harness whose process is a shell script.
type scriptAdapter struct{ script string }

func (scriptAdapter) Name() string                   { return "script" }
func (scriptAdapter) Capabilities() api.Capabilities { return api.Capabilities{} }
func (a scriptAdapter) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", a.script}, Timeout: 2 * time.Minute}, nil
}
func (scriptAdapter) ParseStream(io.Reader) iter.Seq[api.Event] {
	return func(func(api.Event) bool) {}
}

// TestProdInSessionViaPathInSrt (D-342): a session started through the real
// stages.Session with the real srt and a session policy whose owner home is
// denied runs `foreman prod p list` by bare name, although the foreman binary
// lives in a tools directory under that owner home; the daemon side sees the
// run as the caller. A binary placed next to foreman is not on the session PATH.
func TestProdInSessionViaPathInSrt(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	home := liveHome(t, "fmpp")
	owner := filepath.Join(home, "owner")
	tools := filepath.Join(owner, "tools") // not readable from the session: inside OwnerHome
	repo, run := filepath.Join(home, "repo"), filepath.Join(home, "run")
	for _, d := range []string{tools, repo, run, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe := filepath.Join(tools, "foreman")
	if out, err := exec.Command("go", "build", "-o", exe, "github.com/andrewrong/foreman/cmd/foreman").CombinedOutput(); err != nil {
		t.Fatalf("build foreman: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(tools, "otherbin"), []byte("#!/bin/sh\necho other\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	var caller atomic.Value
	socks := server.NewProdSockets(&server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		caller.Store(r.Run)
		return "listed " + r.Project + " for run:" + r.Run, nil
	}})
	l, err := (launch.Launcher{SrtPath: srt, NodeDir: node}).Resolve()
	if err != nil {
		t.Fatal(err)
	}
	script := `cd ` + run + ` || exit 9
foreman prod p list >out.txt 2>err.txt; echo $? >code.txt
command -v otherbin >other.txt 2>&1; echo $? >othercode.txt
printf %s "$PATH" >path.txt`
	s := stages.Session{
		Launcher: l, Exe: exe, ProdSocks: socks, Finish: stages.CodeFinish,
		Policy: policy.Inputs{
			DenyWrite: []string{filepath.Join(home, "db")}, OwnerHome: owner, LocalBind: true,
			SessionGit: policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"},
			Path:       "/usr/bin:/bin",
		},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return scriptAdapter{script}, nil },
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: run, SessionRepo: repo}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	<-h.(*launch.Handle).Done()
	if _, err := s.Collect(context.Background(), job, h, false); err != nil {
		t.Fatal(err)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(run, name))
		if err != nil {
			t.Fatalf("session did not write %s: %v", name, err)
		}
		return strings.TrimSpace(string(b))
	}
	if code, out := read("code.txt"), read("out.txt"); code != "0" || out != "listed p for run:r1" {
		t.Fatalf("foreman prod by bare name: exit %s stdout %q stderr %q, PATH %q", code, out, read("err.txt"), read("path.txt"))
	}
	if got, _ := caller.Load().(string); got != "r1" {
		t.Errorf("daemon side saw run %q, want r1", got)
	}
	if read("othercode.txt") == "0" {
		t.Errorf("otherbin next to foreman is on the session PATH: %q (PATH %q)", read("other.txt"), read("path.txt"))
	}
	if strings.Contains(read("path.txt"), tools) {
		t.Errorf("session PATH %q holds the whole foreman directory", read("path.txt"))
	}
}
