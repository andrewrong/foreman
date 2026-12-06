package model

import (
	"reflect"
	"testing"
)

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
		got := goRunNames(cmd)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", cmd, got, want)
		}
	}
}

// test:acceptance-selected-tests-parse (D-302): the test names an acceptance
// command selects are read from go test -run, pytest -k and explicit pytest
// ids; a selector that cannot be read yields nothing, so callers show the
// raw command only.
func TestAcceptanceSelectedTestsParse(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string][]string{
		"go test ./pkg/... -run 'TestA|TestB'":                             {"TestA", "TestB"},
		"pytest tests -k test_a":                                           {"test_a"},
		`pytest -k "test_a or test_b and not slow"`:                        {"test_a", "test_b", "slow"},
		"pytest tests/test_x.py::test_one tests/y.py::TestC::test_two[p1]": {"test_one", "test_two"},
		"go test ./... && pytest -k test_a":                                {"test_a"},
		"go test ./...":                                                    nil,
		"npm test":                                                         nil,
		"pytest tests":                                                     nil,
	} {
		if got := SelectedTests(cmd); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", cmd, got, want)
		}
	}
	if got := PytestK("pytest tests -k test_a"); got != "test_a" {
		t.Errorf("PytestK = %q", got)
	}
	if got := PytestK("pytest tests"); got != "" {
		t.Errorf("PytestK without -k = %q", got)
	}
}
