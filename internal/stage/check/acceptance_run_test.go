package check

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:acceptance-run-names-must-run (D-272): an acceptance command that is
// `go test -run <names>` passes only when every name actually ran; a pattern
// that matches no test (go prints "no tests to run" and exits 0) fails the item
// and the failure text names the missing tests.
func TestAcceptanceRunNamesMustRun(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	ctx := context.Background()
	w.commit(map[string]string{"sum.go": sumGo("a + b"), "sum_test.go": sumTest})
	run := func(cmd string) model.Event {
		t.Helper()
		r := w.req()
		r.Acceptance = []AcceptanceItem{{ID: "A1", Command: cmd}}
		ev, err := Run(ctx, w.env, r)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}
	cases := []struct {
		name, cmd string
		missing   []string // nil: the item passes
	}{
		{"names exist", "go test ./... -run TestSum", nil},
		{"anchored and quoted", "go test ./... -run '^TestSum$'", nil},
		{"grouped alternation", `go test ./... -run "^(TestSum)$"`, nil},
		{"no -run is untouched", "go test ./...", nil},
		{"missing name", "go test ./... -run TestSumMissing", []string{"TestSumMissing"}},
		{"alternation names only the absent", "go test ./... -run 'TestSum|TestGhost|^TestPhantom$'", []string{"TestGhost", "TestPhantom"}},
		{"after other commands", "test -f sum.go && go test -count=1 -run=TestGhost ./...", []string{"TestGhost"}},
	}
	for _, c := range cases {
		ev := run(c.cmd)
		if c.missing == nil {
			if ev.Name != model.EventCheckPass {
				t.Errorf("%s: %+v, want check_pass", c.name, ev)
			}
			continue
		}
		if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "acceptance-A1" {
			t.Errorf("%s: %+v, want check_fail acceptance-A1", c.name, ev)
			continue
		}
		want := "did not run in any package: " + strings.Join(c.missing, ", ") + "\n"
		if !strings.Contains(ev.LogTail, want) {
			t.Errorf("%s: tail lacks %q:\n%s", c.name, want, ev.LogTail)
		}
	}
}

// test:acceptance-run-names-parse (D-272): the names a `go test -run` pattern
// requires are its top-level `|` alternatives with anchors, a surrounding group
// and any /subtest part removed; only go test commands are looked at.
func TestAcceptanceRunNamesParse(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string][]string{
		"go test ./pkg/... -run TestFooBar":                {"TestFooBar"},
		"go test -run=TestA ./a && go test -run TestB ./b": {"TestA", "TestB"},
		`go test --run "^(TestA|TestB)$" ./...`:            {"TestA", "TestB"},
		"go test ./... -run 'TestA/sub|x'":                 {"TestA"},
		"go test ./... -run 'TestA|^TestB$'":               {"TestA", "TestB"},
		"go test ./... -run 'TestA$' -v -count=1":          {"TestA"},
		"go test ./... -run TestA; echo x":                 {"TestA"},
		"go test ./...":                                    nil,
		"pytest -k test_a":                                 nil,
		"echo go test -run TestA":                          nil,
		"go vet ./... && grep -run TestA f":                nil,
		"go test ./... -run 'Test(A|B)C'":                  {"Test(A|B)C"},
	} {
		got := runNames(cmd)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", cmd, got, want)
		}
	}
}
