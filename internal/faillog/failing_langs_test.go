package faillog

import (
	"slices"
	"testing"
)

// D-732: the failing tests of node:test, pytest and cargo logs are named like
// Go's. The samples are synthetic.
func TestFailingTestsPerLanguage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		log  string
		want []string
	}{
		"go": {"--- FAIL: TestA (0.00s)\n", []string{"TestA"}},
		"node spec": {"✔ ok one (1ms)\n✖ adds numbers (3.1ms)\nℹ fail 1\n\n✖ failing tests:\n\ntest at tests/x.test.ts:5:1\n✖ adds numbers (3.1ms)\n  AssertionError\n",
			[]string{"tests/x.test.ts::adds numbers"}},
		"node tap": {"ok 1 - ok one\nnot ok 2 - subtracts\n  ---\n  location: '/__w/r/r/tests/y.test.js:3:1'\n  ...\nnot ok 3 - later # TODO\n",
			[]string{"subtracts"}},
		"pytest": {"=== short test summary info ===\nFAILED tests/test_a.py::test_x - assert 1 == 2\nFAILED tests/test_a.py::TestC::test_y[a b]\nERROR tests/test_b.py - ImportError\n",
			[]string{"tests/test_a.py::test_x", "tests/test_a.py::TestC::test_y[a b]", "tests/test_b.py"}},
		"cargo":   {"running 2 tests\ntest parser::tests::parses_empty ... FAILED\ntest parser::tests::ok ... ok\n", []string{"parser::tests::parses_empty"}},
		"nextest": {"        FAIL [   0.004s] core parser::tests::parses_empty\n        PASS [   0.004s] core ok\n", []string{"parser::tests::parses_empty"}},
		"build":   {"error[E0425]: cannot find value\nERROR: Process completed with exit code 1.\n", []string{}},
	} {
		if got := FailingTests(c.log); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}
