package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/pipeline/sched"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// test:base-fix-context-carries-log (D-358): the coder session of the red-base
// requirement reads the failing log its goal points at ("see bug.observed")
// in the context.md it is rendered from, not only a goal that names it.
func TestBaseFixContextCarriesLog(t *testing.T) {
	d := failure.BaseRedDraft("ab8eb4c41acd0c52cc175cdc7e78f25875b7cde7", []string{"ci"}, []string{"test-pg"},
		"--- FAIL: TestStore (0.00s)\ninitdb: error: could not create shared memory segment: No space left on device")
	// What the scheduler hands over for this requirement: its goal and its bug.
	brief := sched.Brief{Role: sched.RoleCoder, Goal: d.Spec.Goal, StepID: "R-x-1/S1", StepGoal: d.SingleStep.Goal,
		Bug: &sched.BugInfo{Observed: d.Spec.Bug.Observed, Expected: d.Spec.Bug.Expected, Repro: d.Spec.Bug.Repro}}
	out := ctxmd.Render(briefInput(brief))
	for _, want := range []string{"see bug.observed for the log", "Log excerpt:", "could not create shared memory segment: No space left on device", "Failing jobs: test-pg"} {
		if !strings.Contains(out, want) {
			t.Errorf("coder context lacks %q:\n%s", want, out)
		}
	}
}
