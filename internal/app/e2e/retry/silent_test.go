package retry

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	. "github.com/andrewrong/foreman/internal/app/e2e/kit"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/scripted"
)

func lifecycleConfig(c *app.Config) {
	c.Run = schema.Run{SilentAfter: schema.Duration(15 * time.Minute), SilentBashGrace: schema.Duration(5 * time.Minute), KeepOKStreams: 20}
}

// silentCoder says one thing, tells the test it did by writing to a FIFO the
// test reads (the write blocks until the test is there), and then waits on a
// FIFO nobody opens: a real process that goes silent until it is killed.
func silentCoder(t *testing.T) (sc scripted.Script, said string) {
	t.Helper()
	dir := t.TempDir()
	said, never := filepath.Join(dir, "said"), filepath.Join(dir, "never")
	for _, f := range []string{said, never} {
		if err := syscall.Mkfifo(f, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return scripted.Script{Actions: []scripted.Action{{Say: "working on it"},
		{Write: &scripted.Write{Path: said, Content: "x", NonAtomic: true}}, {Block: never}}}, said
}

// tickNoWait is Tick without waiting for the sessions to exit: a silent
// session never does until foremand ends it.
func tickNoWait(t *testing.T, s *Scenario) {
	t.Helper()
	s.Clk.Advance(time.Second)
	if _, err := s.App.Sched.Tick(context.Background()); err != nil {
		t.Fatalf("tick: %v", err)
	}
}

// A coder session that goes silent for the limit is ended and the step gets a
// new Run, told where the last one stopped; the requirement then finishes. The
// silent Run's evidence is kept (D-108) and the stream of the Run that ended
// well is kept for calibration (D-141 5).
func TestSilentSessionRestartedWithHint(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, Seed, lifecycleConfig)
	silent, said := silentCoder(t)
	s.Q.Push("coder", silent)
	s.Q.Push("coder", CoderCommits("second try", OkFiles()))

	var first RunInfo
	for i := 0; i < 20 && first.ID == ""; i++ {
		tickNoWait(t, s)
		if runs := s.RunsOf("coder"); len(runs) > 0 && runs[0].Status == "running" {
			first = runs[0]
		}
	}
	if first.ID == "" {
		t.Fatal("the coder session did not start")
	}
	if _, err := os.ReadFile(said); err != nil { // returns once the session has written its line
		t.Fatal(err)
	}
	tickNoWait(t, s) // the scheduler sees the stream as it is now
	s.Clk.Advance(14 * time.Minute)
	tickNoWait(t, s)
	if runs := s.RunsOf("coder"); len(runs) != 1 || runs[0].Status != "running" {
		t.Fatalf("coder runs %+v after 14 quiet minutes, want the session left alone", runs)
	}
	s.Clk.Advance(2 * time.Minute)
	tickNoWait(t, s)
	s.Finish()

	if !slices.Contains(s.Rows, "S84") {
		t.Errorf("rows %v lack S84 (the first silence)", s.Rows)
	}
	coders := s.RunsOf("coder")
	if len(coders) != 2 || coders[0].Outcome != "infra" || coders[1].Outcome != "ok" {
		t.Fatalf("coder runs %+v, want an infra Run and then an ok one", coders)
	}
	if _, ok := s.ContextOf(coders[0].ID)["About the previous attempt"]; ok {
		t.Error("the first Run was given a hint")
	}
	hint := s.ContextOf(coders[1].ID)["About the previous attempt"]
	if !strings.Contains(hint, "previous attempt went silent after assistant text: working on it") {
		t.Errorf("second Run's hint %q does not say where the first stopped", hint)
	}
	if n := s.Counter(Step1, "silent"); n != 1 {
		t.Errorf("silent counter %d, want 1", n)
	}
	home := s.F.Home
	if _, err := os.Stat(filepath.Join(home, "runs-failed", coders[0].ID, "stdout.log")); err != nil {
		t.Errorf("evidence of the silent Run was not kept: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(home, "runs-ok", coders[1].ID, "stdout.log")); err != nil || !strings.Contains(string(raw), `"type":"result"`) {
		t.Errorf("stream of the Run that ended well was not kept: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "runs-ok", coders[0].ID)); err == nil {
		t.Error("the stream of a Run that did not end well went to runs-ok")
	}
}

// A coder whose model API answered 529 and left no result is started again in
// the same Run; the second launch's work is accepted and no retry counter is
// spent.
func TestApiErrorRerunInTheSameRun(t *testing.T) {
	t.Parallel()
	s := NewScenarioTuned(t, Seed, lifecycleConfig)
	s.Q.Push("coder", scripted.Script{Actions: []scripted.Action{
		{Finish: &scripted.Finish{Turns: 1, IsError: true, Text: `API Error: 529 {"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`}},
	}})
	s.Q.Push("coder", CoderCommits("after the outage", OkFiles()))
	s.Finish()

	coders := s.RunsOf("coder")
	if len(coders) != 1 || coders[0].Outcome != "ok" {
		t.Fatalf("coder runs %+v, want one Run that ended ok (the rerun happens inside it)", coders)
	}
	if n := s.Counter(Step1, "bad_result") + s.Counter(Step1, "infra"); n != 0 {
		t.Errorf("a retry counter was spent (%d) on an API error that passed", n)
	}
	raw, err := os.ReadFile(s.ArchivePath(coders[0].ID, "api-error-stdout.log"))
	if err != nil || !strings.Contains(string(raw), "overloaded_error") {
		t.Errorf("the log of the first launch was not kept: %v", err)
	}
}
