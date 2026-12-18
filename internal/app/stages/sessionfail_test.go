package stages

import (
	"context"
	"io"
	"iter"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/harness/api"
	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// failStage is the real session stage over the pass-through launcher (the test
// binary serves the launcher, see TestMain) running the failing adapter.
func failStage(t *testing.T, a failingAdapter) (Session, sched.SessionJob) {
	t.Helper()
	dir := func() string {
		d, err := os.MkdirTemp(testkit.ShortRoot(), "fml") // unix socket paths are short on macOS
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
		return d
	}
	stage := Session{
		Launcher: launch.Launcher{PassThrough: true},
		Policy: policy.Inputs{DenyWrite: []string{dir()}, Path: "/usr/bin",
			SessionGit: policy.SessionGit{Name: "s", Email: "s@users.noreply.example", DefaultBranch: "main"}},
		NewAdapter: func(api.Role, *gate.Lease) (api.Adapter, error) { return a, nil },
		Finish:     CodeFinish,
	}
	job := sched.SessionJob{RunID: "r1", StepID: "S1", Role: sched.RoleCoder, RunDir: dir(), SessionRepo: dir()}
	t.Cleanup(func() {
		if d, err := launch.ShortTmpPath(job.RunID, job.RunDir); err == nil {
			os.RemoveAll(d)
		}
	})
	return stage, job
}

// failingAdapter is a model CLI that prints script to the given stream and
// exits with code: the shape of the real failures (the 51 "session exited
// with code 1" coder runs of D-200).
type failingAdapter struct {
	stream string // "stdout" or "stderr"
	script string
}

func (failingAdapter) Name() string                   { return "failing" }
func (failingAdapter) Capabilities() api.Capabilities { return api.Capabilities{} }
func (a failingAdapter) BuildInvocation(api.RunSpec) (api.Invocation, error) {
	redirect := ""
	if a.stream == "stderr" {
		redirect = " >&2"
	}
	return api.Invocation{Argv: []string{"/bin/sh", "-c", "printf '%s\\n' \"$1\"" + redirect + "; exit 1", "sh", a.script}, Timeout: time.Minute}, nil
}
func (failingAdapter) ParseStream(io.Reader) iter.Seq[api.Event] {
	return func(func(api.Event) bool) {}
}

// test:real-session-failures-are-classified (D-200): a real session process
// (the launcher, a real child that exits 1 with the tool's output on stderr or
// stdout) goes through the stage's Start and Collect, and the model.Event that
// reaches the scheduler holds the redacted output tail and the class of the
// failure; the claude checks the scheduler uses before it counts an infra
// failure (quota pause, single rerun) see the same output.
func TestRealSessionFailuresAreClassified(t *testing.T) {
	token := "gh" + "p_" + "R7kQ2mX9vL4tP8wZ3bN6cD1fG5hJ0sA2yU9a"
	cases := []struct {
		name, stream, out string
		wantEvent         string
		wantDetail        string
		wantQuota         bool
		wantRetry         bool
	}{
		{"usage limit on stderr", "stderr", "Claude AI usage limit reached|1764590400", model.EventInfra, "(quota)", true, false},
		{"429 on stdout", "stdout", `{"type":"result","is_error":true,"result":"API Error: 429 rate_limit_error"}`, model.EventInfra, "(quota)", true, false},
		{"529 on stderr", "stderr", "API Error: 529 overloaded_error", model.EventInfra, "(api_overloaded)", false, true},
		{"expired credential holds for the owner", "stderr", "OAuth token has expired. Please run /login " + token, model.EventNeedsAction, "认证失败", false, false},
		{"prompt too long holds for the owner", "stderr", "Prompt is too long", model.EventNeedsAction, "过长", false, false},
		{"sandbox launcher failure", "stderr", "launcher: fork/exec: operation not permitted", model.EventInfra, "(sandbox)", false, false},
		{"unknown failure still keeps its output", "stderr", "something unexpected " + token, model.EventInfra, "session exited with code 1", false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stage, job := failStage(t, failingAdapter{stream: c.stream, script: c.out})
			ctx := context.Background()
			proc, err := stage.Start(ctx, job, func() error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			h := proc.(*launch.Handle)
			<-h.Done()
			ev, err := stage.Collect(ctx, job, h, false)
			if err != nil {
				t.Fatal(err)
			}
			if ev.Name != c.wantEvent || !strings.Contains(ev.Detail, c.wantDetail) {
				t.Errorf("event %q detail %q, want %q containing %q", ev.Name, ev.Detail, c.wantEvent, c.wantDetail)
			}
			if want := strings.TrimSpace(strings.SplitN(c.out, " "+token, 2)[0]); !strings.Contains(ev.Note, want) {
				t.Errorf("note %q lacks the output %q", ev.Note, want)
			}
			if strings.Contains(ev.Note, token) {
				t.Errorf("the token is in the note: %q", ev.Note)
			}
			if _, ok := claude.QuotaEnd(job.RunDir, time.Unix(1_800_000_000, 0)); ok != c.wantQuota {
				t.Errorf("QuotaEnd = %v, want %v", ok, c.wantQuota)
			}
			if _, ok := claude.RetryableEnd(job.RunDir); ok != c.wantRetry {
				t.Errorf("RetryableEnd = %v, want %v", ok, c.wantRetry)
			}
		})
	}
}
