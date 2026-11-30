package repocheck

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"testing"
)

// packageBudgetSeconds is the per-package time limit of C-06.
const packageBudgetSeconds = 180.0

type testEvent struct {
	Action  string  `json:"Action"`
	Package string  `json:"Package"`
	Test    string  `json:"Test"`
	Elapsed float64 `json:"Elapsed"`
}

// budgetViolations reads `go test -json` output and returns one line for every
// package whose elapsed time is over limit seconds.
func budgetViolations(r io.Reader, limit float64) ([]string, error) {
	var out []string
	seen := 0
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			continue // not an event line
		}
		if ev.Test != "" || ev.Package == "" || (ev.Action != "pass" && ev.Action != "fail") {
			continue
		}
		seen++
		if ev.Elapsed > limit {
			out = append(out, fmt.Sprintf("%s: %.1fs > %.0fs", ev.Package, ev.Elapsed, limit))
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if seen == 0 {
		return nil, fmt.Errorf("no package results in the go test -json output")
	}
	sort.Strings(out)
	return out, nil
}

// TestTestBudget is check:test-budget (C-06): no package takes longer than 180s under CI (-race).
// CI runs `go test -json` first and passes the file in FOREMAN_TEST_BUDGET_JSON;
// without it the test is skipped.
func TestTestBudget(t *testing.T) {
	t.Parallel()
	p := os.Getenv("FOREMAN_TEST_BUDGET_JSON")
	if p == "" {
		t.Skip("FOREMAN_TEST_BUDGET_JSON is not set")
	}
	f, err := os.Open(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	v, err := budgetViolations(f, packageBudgetSeconds)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestTestBudgetDetectsViolations(t *testing.T) {
	t.Parallel()
	in := strings.Join([]string{
		`{"Action":"start","Package":"x/slow"}`,
		`{"Action":"pass","Package":"x/slow","Test":"TestA","Elapsed":99}`,
		`{"Action":"pass","Package":"x/slow","Elapsed":30.5}`,
		`{"Action":"fail","Package":"x/failing","Elapsed":31}`,
		`{"Action":"pass","Package":"x/edge","Elapsed":30}`,
		`{"Action":"pass","Package":"x/fast","Elapsed":0.4}`,
		`{"Action":"skip","Package":"x/none"}`,
		`not json`,
	}, "\n")
	v, err := budgetViolations(strings.NewReader(in), 30)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 || !strings.HasPrefix(v[0], "x/failing:") || !strings.HasPrefix(v[1], "x/slow:") {
		t.Errorf("violations %q, want x/failing and x/slow only (test-level elapsed and the limit itself do not count)", v)
	}
	if _, err := budgetViolations(strings.NewReader("garbage\n"), 30); err == nil {
		t.Error("input without package results must be an error, not a pass")
	}
}
