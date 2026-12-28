package stages

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
)

// test:session-request-carries-proven-samples (D-666): a proven sample of the
// brief reaches the session under its .fake name, any other under its own.
func TestSessionRequestCarriesProvenSamples(t *testing.T) {
	t.Parallel()
	r := (Session{}).request(sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: sched.RoleCoder, RunDir: "/run/r1", SessionRepo: t.TempDir(),
		Brief: sched.Brief{Role: sched.RoleCoder, StepID: "r/S1", Goal: "g", Inputs: []sched.InputSample{
			{Name: "new", Sample: `{}`, Proven: true}, {Name: "old", Sample: `{}`}}}})
	for i, want := range []string{"/run/r1/inputs/01-new.fake.json", "/run/r1/inputs/02-old"} {
		if r.Inputs[i].Path != want || !strings.Contains(r.Context, "`"+want+"`") {
			t.Errorf("input %d: path %q, want %q\n%s", i, r.Inputs[i].Path, want, r.Context)
		}
	}
}
