package check

import (
	"context"
	"strings"
	"testing"
)

// test:probe-programs-in-check-env (D-309): programs are resolved with
// `command -v` through the check stage's own sandbox on a checkout of the head;
// the ones that do not resolve come back, the ones that do not.
func TestProbeProgramsInCheckEnv(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	hr := w.healthReq(w.fetchHead())
	missing, err := ProbePrograms(context.Background(), w.env, hr, []string{"sh", "nosuchprog-zz", "go", "another-missing-zz"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(missing, ","); got != "nosuchprog-zz,another-missing-zz" {
		t.Errorf("missing = %q, want nosuchprog-zz,another-missing-zz", got)
	}
	missing, err = ProbePrograms(context.Background(), w.env, hr, []string{"sh"})
	if err != nil || len(missing) != 0 {
		t.Errorf("sh: missing %v err %v, want none", missing, err)
	}
}
