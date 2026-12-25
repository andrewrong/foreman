package check

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// dialRefused: the line a test prints when it provokes a refused connection on
// purpose (real log of run r3ff, 2026-12-25, port and paths scrubbed).
const dialRefused = `Post "http://127.0.0.1:51461/v1": dial tcp 127.0.0.1:51461: connect: connection refused`

func dialRedTest() string {
	return `package sum

import "testing"

func TestSum(t *testing.T) {
	// covers: A1
	if Sum(1, 2) != 3 {
		t.Fatal(` + strconv.Quote("error holds the key: "+dialRefused) + `)
	}
}
`
}

// test:red-green-dial-in-named-failure-is-red (D-626): a test-only commit that is
// red on a named test whose output echoes a refused dial is the expected red,
// not an unreachable service: the history passes.
func TestRedGreenDialInNamedFailureIsRed(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b")})
	w.commit(map[string]string{"sum_test.go": dialRedTest()})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	mustPass(t, ev, err)
}

// test:red-green-dial-without-named-test-stays-infra (D-626): a refused dial that
// no named failing test owns (the package dies at init) is still the
// environment's.
func TestRedGreenDialWithoutNamedTestStaysInfra(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b")})
	w.commit(map[string]string{"sum_test.go": "package sum\n\nimport \"testing\"\n\nfunc init() { panic(`" + dialRefused + "`) }\n\n// covers: A1\nfunc TestSum(t *testing.T) {}\n"})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	ev, err := Run(context.Background(), w.env, w.redGreenReq("A1"))
	if err != nil || ev.Name != model.EventInfra || !strings.Contains(ev.Detail, "service unreachable (dial)") {
		t.Fatalf("event %+v err %v, want an infra event for the dial", ev, err)
	}
}
