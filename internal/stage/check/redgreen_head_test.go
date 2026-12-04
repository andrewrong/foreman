package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const pgTaggedTest = `//go:build pg

package sum

import "testing"

// covers: A1
func TestPgSum(t *testing.T) {
	if Sum(1, 2) != 3 {
		t.Fatal("Sum(1, 2) != 3")
	}
}
`

// test:red-green-head-covers-decide (D-295): which tests must be seen red is decided
// by the covers markers at the head, and a test is the same test when package and name
// match, whatever file it sits in. The history of R-optdesk-98: a covers test in a
// build-tagged file, a later commit that writes the real covers test without the
// tag, the tagged one dropping its marker, then the covers test moving to a new file.
func TestRedGreenHeadCoversDecide(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"pg_test.go": pgTaggedTest})
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"pg_test.go": strings.Replace(pgTaggedTest, "// covers: A1\n", "", 1)})
	w.commit(map[string]string{"sum_test.go": "package sum\n", "sum2_test.go": coveredSumTest}) // the test moves to another file
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass:\n%s", ev, err, ev.Detail)
	}
}

// test:red-green-reports-tagged-covers-test-not-run (D-295): a covers test in a
// build-tagged file is not run by L0; the finding says so and says what to use
// instead, not that the test "already passes".
func TestRedGreenReportsTaggedCoversTestNotRun(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	w.commit(map[string]string{"pg_test.go": pgTaggedTest})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventCheckFail {
		t.Fatalf("event %+v, %v; want check_fail", ev, err)
	}
	for _, want := range []string{"TestPgSum", "not run by L0", "build tag", "CI", "fake"} {
		if !strings.Contains(ev.Detail, want) {
			t.Errorf("detail lacks %q:\n%s", want, ev.Detail)
		}
	}
	if strings.Contains(ev.Detail, "already passes") {
		t.Errorf("a test L0 never ran was reported as passing:\n%s", ev.Detail)
	}
}
