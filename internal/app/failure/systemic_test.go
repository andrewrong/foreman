package failure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

func launchFailure(run string, at time.Time, detail string) sched.RunFailure {
	return sched.RunFailure{RunID: run, StepID: "R-p-1/S" + run[1:], Role: "coder", At: at,
		Signature: state.FailureSignature([]string{"launch"}, detail), Detail: detail}
}

// Two different Runs failing the same way within ten minutes is reported to
// the owner once; a repeat Run, other signatures, failures that are far apart
// and further Runs of the same incident are not.
func TestSystemicFailureNotifiedOnce(t *testing.T) {
	var sent []string
	s := &Systemic{Send: func(_ context.Context, text string) error { sent = append(sent, text); return nil }}
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	const launch = "fork/exec ./bin/foreman: no such file or directory"

	observe(s, ctx, launchFailure("r1", t0, launch))
	observe(s, ctx, launchFailure("r1", t0.Add(time.Minute), launch)) // the same Run again
	if len(sent) != 0 {
		t.Fatalf("one Run failing twice was reported: %v", sent)
	}
	observe(s, ctx, launchFailure("r2", t0.Add(2*time.Minute), "something else: broke"))
	if len(sent) != 0 {
		t.Fatalf("two Runs with different signatures were reported: %v", sent)
	}
	// the digits of a Run-specific path do not change the signature (D-138)
	observe(s, ctx, launchFailure("r3", t0.Add(3*time.Minute), launch+" 7"))
	if len(sent) != 1 {
		t.Fatalf("%d messages after the second Run failed the same way, want 1", len(sent))
	}
	for _, want := range []string{"系统性失败", "r1", "r3", "launch: fork/exec", "no such file or directory", "没有暂停派发"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, sent[0])
		}
	}
	observe(s, ctx, launchFailure("r4", t0.Add(4*time.Minute), launch))
	observe(s, ctx, launchFailure("r5", t0.Add(30*time.Minute), launch))
	if len(sent) != 1 {
		t.Fatalf("%d messages while the same incident goes on, want 1", len(sent))
	}

	// An hour without that failure ends the incident; a new one is reported again.
	later := t0.Add(30*time.Minute + 2*time.Hour)
	observe(s, ctx, launchFailure("r6", later, launch))
	if len(sent) != 1 {
		t.Fatalf("one Run of a new incident was reported: %d messages", len(sent))
	}
	observe(s, ctx, launchFailure("r7", later.Add(time.Minute), launch))
	if len(sent) != 2 {
		t.Fatalf("%d messages after a second incident, want 2", len(sent))
	}

	// Failures more than ten minutes apart are not an incident.
	var far []string
	f := &Systemic{Send: func(_ context.Context, text string) error { far = append(far, text); return nil }}
	observe(f, ctx, launchFailure("r8", t0, "boom: x"))
	observe(f, ctx, launchFailure("r9", t0.Add(11*time.Minute), "boom: x"))
	if len(far) != 0 {
		t.Fatalf("failures 11 minutes apart were reported: %v", far)
	}
}

// observe reports a failure and waits for its notice to be delivered.
func observe(s *Systemic, ctx context.Context, f sched.RunFailure) {
	s.Observe(ctx, f)
	s.Wait()
}

// A step put on the infra backoff by repeated Tick errors is reported at once,
// once per step and error, in Chinese with the error text (D-149); it does not
// also count as a systemic signature.
func TestTickErrorNotifiedOnce(t *testing.T) {
	var sent []string
	s := &Systemic{Send: func(_ context.Context, text string) error { sent = append(sent, text); return nil }}
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	fail := func(run, step, msg string, at time.Time) sched.RunFailure {
		d := model.TickErrorPrefix + msg
		return sched.RunFailure{RunID: run, StepID: step, Role: "check", At: at, Detail: d,
			Signature: state.FailureSignature([]string{"infra"}, d)}
	}
	const miss = "toolchain: python@3.12.16 is declared in mise.toml but not installed; run `mise install`"
	observe(s, ctx, fail("r1", "R-p-1/S1", miss, t0))
	observe(s, ctx, fail("r2", "R-p-1/S1", miss, t0.Add(time.Minute)))
	observe(s, ctx, fail("r3", "R-p-1/S1", miss, t0.Add(2*time.Minute)))
	if len(sent) != 1 {
		t.Fatalf("%d messages for one step and error, want 1: %v", len(sent), sent)
	}
	for _, want := range []string{"R-p-1/S1", "python@3.12.16", "mise install", "退避"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("message lacks %q:\n%s", want, sent[0])
		}
	}
	observe(s, ctx, fail("r4", "R-p-1/S1", "other: broke", t0.Add(3*time.Minute)))
	if len(sent) != 2 {
		t.Fatalf("%d messages after a different error, want 2", len(sent))
	}
}
