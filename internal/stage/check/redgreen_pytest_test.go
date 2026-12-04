package check

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

const pytestHeader = "============================= test session starts ==============================\nplatform linux -- Python 3.12.4, pytest-8.3.2, pluggy-1.5.0\nrootdir: /work/optdesk\nconfigfile: pyproject.toml\n"

const pytestSummary = "=========================== short test summary info ============================\n"

// test:red-green-pytest-red (D-285): pytest reds are judged by what pytest
// prints: a FAILED test (assertion or any failure in the body) and a collection
// error naming a missing symbol are red for the right reason; a syntax error,
// an environment failure, a fixture error and an empty collection are not.
func TestRedGreenPytestRed(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		out  string
		pass bool
	}{
		"assertion failure":             {pass: true, out: pytestHeader + "collected 3 items\n\ntests/test_calc.py .F.                                                  [100%]\n\n=================================== FAILURES ===================================\n_______________________________ test_total_discount ____________________________\n\n    def test_total_discount():\n>       assert total(10, 2) == 18\nE       assert 20 == 18\n\ntests/test_calc.py:9: AssertionError\n" + pytestSummary + "FAILED tests/test_calc.py::test_total_discount - assert 20 == 18\n========================= 1 failed, 2 passed in 0.04s =========================\n"},
		"failure in the body":           {pass: true, out: pytestHeader + "collected 1 item\n\n" + pytestSummary + "FAILED tests/test_calc.py::TestCart::test_add - TypeError: add() takes 1 positional argument but 2 were given\n============================== 1 failed in 0.03s ===============================\n"},
		"import error at collection":    {pass: true, out: pytestHeader + "collected 0 items / 1 error\n\n==================================== ERRORS ====================================\n_____________________ ERROR collecting tests/test_calc.py ______________________\nImportError while importing test module '/work/optdesk/tests/test_calc.py'.\ntests/test_calc.py:1: in <module>\n    from optdesk.calc import discount\nE   ImportError: cannot import name 'discount' from 'optdesk.calc' (/work/optdesk/optdesk/calc.py)\n" + pytestSummary + "ERROR tests/test_calc.py - ImportError: cannot import name 'discount' from 'optdesk.calc'\n!!!!!!!!!!!!!!!!!!!! Interrupted: 1 error during collection !!!!!!!!!!!!!!!!!!!!\n===================== no tests ran in 0.05s =====================\n"},
		"module not found":              {pass: true, out: pytestHeader + "collected 0 items / 1 error\n\n" + pytestSummary + "ERROR tests/test_prices.py - ModuleNotFoundError: No module named 'optdesk.prices'\n!!!!!!!!!!!!!!!!!!!! Interrupted: 1 error during collection !!!!!!!!!!!!!!!!!!!!\n"},
		"attribute error in test":       {pass: true, out: pytestHeader + pytestSummary + "FAILED tests/test_calc.py::test_x - AttributeError: module 'optdesk.calc' has no attribute 'discount'\n"},
		"name error at collection":      {pass: true, out: pytestHeader + pytestSummary + "ERROR tests/test_calc.py - NameError: name 'discount' is not defined\n"},
		"syntax error in test file":     {out: pytestHeader + "collected 0 items / 1 error\n\n" + pytestSummary + "ERROR tests/test_calc.py\n!!!!!!!!!!!!!!!!!!!! Interrupted: 1 error during collection !!!!!!!!!!!!!!!!!!!!\nE     File \"/work/optdesk/tests/test_calc.py\", line 4\nE       def test_x(:\nE   SyntaxError: invalid syntax\n"},
		"syntax error in summary":       {out: pytestHeader + "ERROR tests/test_calc.py - SyntaxError: invalid syntax\n"},
		"missing pytest":                {out: "error: Failed to spawn: `pytest`\n  Caused by: No such file or directory (os error 2)\n"},
		"uv lock failure":               {out: "  x No solution found when resolving dependencies:\nerror: Failed to resolve dependencies\n"},
		"command not found":             {out: "sh: uv: command not found\n"},
		"no pytest module":              {out: "ERROR tests/test_calc.py - ModuleNotFoundError: No module named 'pytest'\n"},
		"nothing collected":             {out: pytestHeader + "collected 0 items\n\n============================ no tests ran in 0.01s =============================\n"},
		"fixture error":                 {out: pytestHeader + "collected 1 item\n\n" + pytestSummary + "ERROR tests/test_calc.py::test_x - fixture 'tmp_db' not found\n========================= 1 error in 0.02s =========================\n"},
		"syntax error beside a failure": {out: pytestHeader + "FAILED tests/test_a.py::test_x - assert 1 == 2\nERROR tests/test_b.py - SyntaxError: invalid syntax\n"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorld(t)
			w.commit(map[string]string{"sum_test.go": coveredSumTest, "test_out.txt": tc.out})
			w.commit(map[string]string{"prod.txt": "done\n"})
			r := w.redGreenReq("A1")
			r.Commands = [][]string{{"sh", "-c", "test -f prod.txt || { cat test_out.txt; exit 1; }"}}
			ev, err := Run(context.Background(), w.env, r)
			if err != nil {
				t.Fatal(err)
			}
			if tc.pass && ev.Name != model.EventCheckPass {
				t.Fatalf("event %+v; want check_pass (red for the right reason)", ev)
			}
			if !tc.pass && (ev.Name != model.EventCheckFail || !strings.Contains(ev.Detail, "right reason")) {
				t.Fatalf("event %+v; want check_fail about the right reason", ev)
			}
		})
	}
}
