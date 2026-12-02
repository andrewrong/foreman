package failure

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
)

// test:systemic-notice-names-real-conflict (D-197): the log tail a coder gets
// for a real conflict with the default branch is what the owner's notice
// quotes. It must name the content conflict and the files, not the "make
// sure the checks still pass" instruction (what R-50 showed).
func TestSystemicNoticeNamesRealConflict(t *testing.T) {
	var sent []string
	s := &Systemic{Send: func(_ context.Context, text string) error { sent = append(sent, text); return nil }}
	ctx := context.Background()
	t0 := time.Unix(1_800_000_000, 0)
	tail := integrate.DefaultConflictTail([]string{"cmd/ot/pagelist_test.go", "cmd/ot/pagereg_test.go"})
	for i, run := range []string{"r1", "r2"} {
		observe(s, ctx, sched.RunFailure{RunID: run, StepID: "R-p-1/S" + run[1:], Role: "coder", At: t0.Add(time.Duration(i) * time.Minute),
			Signature: state.FailureSignature([]string{"check"}, tail), Detail: tail})
	}
	if len(sent) != 1 {
		t.Fatalf("%d notices, want 1", len(sent))
	}
	for _, want := range []string{"Real content conflict with the default branch", "cmd/ot/pagelist_test.go", "cmd/ot/pagereg_test.go"} {
		if !strings.Contains(sent[0], want) {
			t.Errorf("notice lacks %q:\n%s", want, sent[0])
		}
	}
	if strings.Contains(sent[0], "make sure the checks") {
		t.Errorf("notice quotes the instruction:\n%s", sent[0])
	}
}
