package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:red-green-replay-narrowed (D-640): a replayed test commit runs only the
// added tests, with the command's own flags, and no lint command (D-655); the
// final head still runs the whole suite and the lint.
func TestRedGreenReplayNarrowed(t *testing.T) {
	t.Parallel()
	ran := filepath.Join(t.TempDir(), "other-ran")
	w := newWorldSeeded(t, nil, map[string]string{"sum.go": sumGo("a - b"),
		"other/other_test.go": "package other\n\nimport (\n\t\"os\"\n\t\"testing\"\n)\n\nfunc TestOther(t *testing.T) {\n\tf, err := os.OpenFile(\"" + ran + "\", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)\n\tif err != nil {\n\t\tt.Fatal(err)\n\t}\n\tf.WriteString(\"x\")\n}\n"})
	w.commit(map[string]string{"sum_test.go": coveredSumTest})
	w.commit(map[string]string{"sum.go": sumGo("a + b")})
	r := w.redGreenReq("A1")
	r.Commands = [][]string{{"go", "vet", "./..."}, {"go", "test", "-count=1", "-tags", "pg", "./..."}}
	ev := checkWant(t, w.env, r, model.EventCheckPass)
	if strings.Contains(ev.Note, RedGreenWarning) {
		t.Fatalf("note %q; want the narrowed run judged red", ev.Note)
	}
	log := readLog(t, r)
	for _, want := range []string{"# red-green replay: skipped, lint command: go vet ./...\n", "$ go test -v -run ^(TestSum)$ -count=1 -tags pg .\n", "# red-green replay: narrowed to the added tests TestSum\n"} {
		if !strings.Contains(log, want) || strings.Contains(log, "$ go vet") {
			t.Errorf("vet was replayed, or the log lacks %q:\n%s", want, log)
		}
	}
	if b, _ := os.ReadFile(ran); string(b) != "x" {
		t.Errorf("unrelated test ran %d times; want once, at the final head", len(b))
	}
}

// fakeRunner stands in for pytest ("sh run pytest"): red without prod.txt.
const fakeRunner = `if [ -f prod.txt ]; then exit 0; fi
if [ -f tests/kill.txt ]; then kill -9 $$; fi
if [ -f tests/zero.txt ]; then
  case "$*" in *-k*) echo "no tests ran"; exit 5;; esac
  exit 0
fi
echo "FAILED tests/test_a.py::test_total - assert 0 == 1"; exit 1
`

// test:red-green-replay-verdicts (D-640, D-655): the replay never runs a whole
// suite it can read; a command whose selection it cannot read runs as before.
func TestRedGreenReplayVerdicts(t *testing.T) {
	t.Parallel()
	pyTest := map[string]string{"tests/test_a.py": "def test_total():\n    # covers: A1\n    assert total() == 1\n"}
	pytest, pySeed := []string{"sh", "run", "pytest"}, map[string]string{"run": fakeRunner, "calc.py": "x = 1\n"}
	ran := func(extra string) map[string]string {
		return map[string]string{"tests/test_a.py": pyTest["tests/test_a.py"], extra: "1\n"}
	}
	done := map[string]string{"prod.txt": "done\n"}
	sum := map[string]string{"sum.go": sumGo("a + b")}
	const narrowed, skipped = "# red-green replay: narrowed", "# red-green replay: skipped, no added test to run: "
	tsTest := map[string]string{"a.test.tsx": "// covers: A1\nit('adds', () => {})\n"}
	for name, tc := range map[string]struct {
		seed, test, fix map[string]string
		cmd             []string
		warn, log       string
		infra           bool
	}{
		"compile failure":         {test: map[string]string{"sum_test.go": coveredSumTest}, fix: sum, log: narrowed},
		"already passes":          {seed: sum, test: map[string]string{"sum_test.go": coveredSumTest}, fix: done, warn: "already passes", log: narrowed},
		"no test selected":        {seed: sum, test: map[string]string{"sum_windows_test.go": coveredSumTest}, fix: done, warn: "could not be replayed", log: narrowed},
		"syntax error":            {seed: sum, test: map[string]string{"sum_test.go": coveredSumTest + "func (\n"}, fix: map[string]string{"sum_test.go": coveredSumTest}, warn: "right reason", log: narrowed},
		"unreadable command":      {test: map[string]string{"sum_test.go": coveredSumTest}, fix: sum, cmd: []string{"go", "test", "-run", ".", "./..."}, log: "$ go test -run . ./...\n"},
		"script, never red":       {seed: map[string]string{"run": fakeRunner, "prod.txt": "x"}, test: tsTest, fix: done, cmd: []string{"sh", "run", "make", "test"}, warn: "already passes", log: "$ sh run make test\n"},
		"frontend commit":         {seed: sum, test: tsTest, fix: done, cmd: []string{"go", "test", "./..."}, warn: "could not be replayed", log: skipped + "go test ./..."},
		"vitest":                  {seed: pySeed, test: tsTest, fix: done, cmd: []string{"sh", "run", "vitest", "run", "src/x.test.ts"}, log: "$ sh run vitest run a.test.tsx\n"},
		"test dir helper":         {test: map[string]string{"sum_test.go": coveredSumTest, "testdata/g.go": "package g\n"}, fix: sum, cmd: []string{"go", "test", "./..."}, log: "$ go test -v -run ^(TestSum)$ .\n"},
		"pytest":                  {seed: pySeed, test: pyTest, fix: done, cmd: pytest, log: narrowed},
		"pytest selected no test": {seed: pySeed, test: ran("tests/zero.txt"), fix: done, cmd: pytest, warn: "could not be replayed", log: narrowed},
		"killed":                  {seed: pySeed, test: ran("tests/kill.txt"), fix: done, cmd: pytest, infra: true, log: narrowed},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldSeeded(t, nil, tc.seed)
			w.commit(tc.test)
			w.commit(tc.fix)
			r := w.redGreenReq("A1")
			if tc.cmd != nil {
				r.Commands = [][]string{tc.cmd}
			}
			ev := checkRun(t, w.env, r)
			switch {
			case tc.infra:
				if ev.Name != model.EventInfra {
					t.Fatalf("event %+v; want infra", ev)
				}
			case tc.warn != "":
				wantWarning(t, ev, nil, tc.warn)
			case ev.Name != model.EventCheckPass || strings.Contains(ev.Note, RedGreenWarning):
				t.Fatalf("event %+v; want a clean check_pass", ev)
			}
			if log := readLog(t, r); !strings.Contains(log, tc.log) {
				t.Errorf("replay log lacks %q:\n%s", tc.log, log)
			}
		})
	}
}
