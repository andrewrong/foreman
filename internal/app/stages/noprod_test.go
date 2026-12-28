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
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/testkit"
)

// envDump is an adapter whose process writes its environment to a file.
type envDump struct{ out string }

func (envDump) Name() string                   { return "envdump" }
func (envDump) Capabilities() api.Capabilities { return api.Capabilities{} }
func (e envDump) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	return api.Invocation{Argv: []string{"/bin/sh", "-c", `env > ` + e.out}, Timeout: time.Minute}, nil
}
func (envDump) ParseStream(io.Reader) iter.Seq[api.Event] {
	return func(func(api.Event) bool) {}
}

// envSession is a session whose process dumps its environment to the returned file.
func envSession(t *testing.T) (Session, sched.SessionJob, string) {
	t.Helper()
	runDir := testkit.ShortDir(t, "fmp")
	out := filepath.Join(runDir, "env.txt")
	s := Session{
		Launcher: launch.Launcher{PassThrough: true},
		Policy: policy.Inputs{DenyWrite: []string{testkit.ShortDir(t, "fmp")}, Path: "/usr/bin:/bin",
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"}},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return envDump{out: out}, nil },
		Finish:     CodeFinish,
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: runDir, SessionRepo: testkit.ShortDir(t, "fmp")}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	return s, job, out
}

// startEnv starts the session and returns the environment its process saw.
func startEnv(t *testing.T, s sessionStarter, job sched.SessionJob, out string) string {
	t.Helper()
	h, err := s.Start(context.Background(), job, func() error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	<-h.(*launch.Handle).Done()
	if _, err := os.Stat(out); err != nil { // say why the process wrote nothing
		t.Fatalf("session wrote no %s: exit %+v, stderr: %s", filepath.Base(out),
			h.(*launch.Handle).Exit(), testkit.ReadFile(t, filepath.Join(job.RunDir, "stderr.log")))
	}
	return testkit.ReadFile(t, out)
}

type sessionStarter interface {
	Start(context.Context, sched.SessionJob, func() error) (sched.Proc, error)
}

// test:prod-session-has-no-prod-access (D-648): a coder, reviewer or intake
// session is told it has no live data, gets no prod socket or instructions, and
// is marked as a pipeline session so that foreman prod refuses in it.
func TestProdSessionHasNoProdAccess(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		role   string
		prompt string
	}{
		{sched.RoleCoder, ctxmd.CoderPrompt()},
		{sched.RoleReviewer, ctxmd.ReviewerPrompt()},
		{sched.RoleIntake, ctxmd.IntakePrompt()},
	} {
		s, job, out := envSession(t)
		job.Role = c.role
		s.Prompt = c.prompt
		var stage sessionStarter = s
		if c.role == sched.RoleIntake {
			job.Intake = &model.IntakeInput{}
			stage = NewIntake(s, validate.LocalEnv{})
		}
		env := startEnv(t, stage, job, out)
		prompt := testkit.ReadFile(t, filepath.Join(job.RunDir, "prompt.md"))
		if strings.Contains(env, "FOREMAN_PROD") {
			t.Errorf("%s: session environment names prod:\n%s", c.role, env)
		}
		if !strings.Contains(env, "FOREMAN_PIPELINE_SESSION=1\n") {
			t.Errorf("%s: session is not marked as a pipeline session:\n%s", c.role, env)
		}
		if strings.Contains(prompt, "foreman prod") || strings.Contains(prompt, "FOREMAN_PROD") {
			t.Errorf("%s: prompt still tells the session to use foreman prod:\n%s", c.role, prompt)
		}
		if !strings.Contains(prompt, "You have no live data") {
			t.Errorf("%s: prompt does not say there is no live data:\n%s", c.role, prompt)
		}
	}
}
