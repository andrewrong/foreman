package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const coveredPresenceTest = `package presence_test

import (
	"testing"

	"example.test/sum/internal/presence"
)

// covers: A1
func TestOnline(t *testing.T) {
	t.Parallel()
	if !presence.Online("a") {
		t.Fatal("a is offline")
	}
}
`

const presenceGo = "package presence\n\nfunc Online(id string) bool { return id != \"\" }\n"

// TestRedGreenAcceptsNewPackageTestFirst (D-282): a test added in a directory
// that has no production code yet fails L0's `go vet` with "no non-test Go files";
// that is the right red, not a lint failure (R-optdesk-102).
func TestRedGreenAcceptsNewPackageTestFirst(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.commit(map[string]string{"internal/presence/presence_test.go": coveredPresenceTest})
	w.commit(map[string]string{"internal/presence/presence.go": presenceGo})
	r := w.redGreenReq("A1")
	r.Commands = [][]string{{"go", "vet", "./..."}, {"go", "test", "./..."}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v, %v; want check_pass", ev, err)
	}
}

// The missing-package red is tight: the same message for another directory than
// the test's own does not excuse the commit.
func TestRedGreenRejectsMissingCodeOfOtherPackage(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"internal/other/doc_test.go": "package other_test\n\nimport _ \"example.test/sum/internal/other\"\n"})
	w.commit(map[string]string{"internal/presence/presence_test.go": coveredPresenceTest})
	w.commit(map[string]string{"internal/presence/presence.go": presenceGo, "internal/other/doc.go": "package other\n"})
	r := w.redGreenReq("A1")
	r.Commands = [][]string{{"go", "vet", "./..."}, {"go", "test", "./..."}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckFail || !strings.Contains(ev.Detail, "not a test failure") {
		t.Fatalf("event %+v, %v; want check_fail not a test failure", ev, err)
	}
}

// A vet failure that is not about missing production code stays rejected.
func TestRedGreenRejectsUnrelatedVetFailure(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a + b")})
	bad := "package sum\n\nimport \"testing\"\n\n// covers: A1\nfunc TestBad(t *testing.T) {\n\tt.Errorf(\"%d\", \"x\")\n}\n"
	w.commit(map[string]string{"bad_test.go": bad})
	w.commit(map[string]string{"bad_test.go": strings.Replace(bad, "%d", "%s", 1)})
	r := w.redGreenReq("A1")
	r.Commands = [][]string{{"go", "vet", "./..."}}
	ev, err := Run(context.Background(), w.env, r)
	if err != nil || ev.Name != model.EventCheckFail || !strings.Contains(ev.Detail, "not a test failure") {
		t.Fatalf("event %+v, %v; want check_fail not a test failure", ev, err)
	}
}
