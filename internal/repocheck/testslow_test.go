package repocheck

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// Per-test wall time (D-268). A test that waits for a real timeout is slow no
// matter what the source looks like, so the effect is checked too: no leaf test
// (one without subtests) may run longer than the limit unless it is allowed with
// a reason.

// slowTestSeconds is the per-test limit on a plain run; CI runs under -race in
// parallel shards and sets FOREMAN_TEST_SLOW_SECONDS higher (see slowTestLimit).
const slowTestSeconds = 5.0

// slowAllowCeiling bounds even an allowed test: a package has 180s in CI, so an
// honest heavy test that passes 170s is hung or must be split.
const slowAllowCeiling = 170.0

// slowTestAllow lists tests allowed to exceed the limit, by "package.Test",
// with the reason. Real waits on the clock are not allowed here: the analyzer
// (check:no-real-wait) forbids them in source, so a test in this list is slow
// because of work (real subprocesses, builds, exhaustive search), not waiting.
// Times seen on CI under -race: stage/check 112s, blueprint 80s, launch 47s.
func slowTestAllow() map[string]string {
	const mod = "github.com/andrewrong/foreman/internal/"
	return map[string]string{
		mod + "stage/check.TestHealthCheckPrunesWhatWarmProvides":                        "runs the real health check with a warmed Go cache: real go builds and vet per case",
		mod + "pipeline/state/blueprint.TestBlueprintInvariantsHoldAfterEveryTransition": "exhaustive property check: every blueprint transition is replayed against the invariants",
		mod + "sandbox/launch.TestWarmCacheRunsNoProjectCode":                            "real warm-cache run in a sandbox: go and node toolchains execute for real",
	}
}

// slowTestLimit is the limit in seconds: FOREMAN_TEST_SLOW_SECONDS when set.
func slowTestLimit(t *testing.T) float64 {
	t.Helper()
	s := os.Getenv("FOREMAN_TEST_SLOW_SECONDS")
	if s == "" {
		return slowTestSeconds
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		t.Fatalf("FOREMAN_TEST_SLOW_SECONDS=%q is not a positive number", s)
	}
	return v
}

// testElapsed reads `go test -json` output into "package.Test" -> seconds.
func testElapsed(r io.Reader) (map[string]float64, error) {
	elapsed := map[string]float64{}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	for sc.Scan() {
		var ev testEvent
		if json.Unmarshal([]byte(strings.TrimSpace(sc.Text())), &ev) != nil {
			continue
		}
		if ev.Test != "" && ev.Package != "" && (ev.Action == "pass" || ev.Action == "fail") {
			elapsed[ev.Package+"."+ev.Test] = ev.Elapsed
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(elapsed) == 0 {
		return nil, fmt.Errorf("no test results in the go test -json output")
	}
	return elapsed, nil
}

// slowTests returns one line for every leaf test over limit seconds that is not
// in allow. A parent test is the sum of its subtests and is not counted.
func slowTests(r io.Reader, limit float64, allow map[string]string) ([]string, error) {
	elapsed, err := testElapsed(r)
	if err != nil {
		return nil, err
	}
	parents := map[string]bool{}
	for name := range elapsed {
		if i := strings.LastIndex(name, "/"); i >= 0 {
			parents[name[:i]] = true
		}
	}
	var out []string
	for name, sec := range elapsed {
		if parents[name] || sec <= limit {
			continue
		}
		if _, ok := allow[name]; !ok {
			out = append(out, fmt.Sprintf("%s: %.1fs > %.0fs", name, sec, limit))
		} else if sec > slowAllowCeiling {
			out = append(out, fmt.Sprintf("%s: %.1fs > allowance ceiling %.0fs", name, sec, slowAllowCeiling))
		}
	}
	sort.Strings(out)
	return out, nil
}

// TestTestSlow is check:test-slow (D-268): CI passes the go test -json file
// in FOREMAN_TEST_BUDGET_JSON like TestTestBudget; without it the test is skipped.
func TestTestSlow(t *testing.T) {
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
	v, err := slowTests(f, slowTestLimit(t), slowTestAllow())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestTestSlowDetectsViolations(t *testing.T) {
	t.Parallel()
	in := strings.Join([]string{
		`{"Action":"pass","Package":"x/p","Test":"TestFast","Elapsed":0.2}`,
		`{"Action":"pass","Package":"x/p","Test":"TestSlow","Elapsed":9}`,
		`{"Action":"pass","Package":"x/p","Test":"TestParent/sub","Elapsed":6}`,
		`{"Action":"pass","Package":"x/p","Test":"TestParent","Elapsed":12}`,
		`{"Action":"fail","Package":"x/p","Test":"TestFailing","Elapsed":7}`,
		`{"Action":"pass","Package":"x/p","Test":"TestAllowed","Elapsed":8}`,
		`{"Action":"pass","Package":"x/p","Test":"TestEdge","Elapsed":5}`,
		`{"Action":"pass","Package":"x/p","Test":"TestAllowedButHung","Elapsed":200}`,
		`{"Action":"pass","Package":"x/p","Elapsed":40}`,
		`not json`,
	}, "\n")
	v, err := slowTests(strings.NewReader(in), 5, map[string]string{"x/p.TestAllowed": "cpu bound", "x/p.TestAllowedButHung": "cpu bound"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"x/p.TestAllowedButHung: 200.0s > allowance ceiling 170s", "x/p.TestFailing: 7.0s > 5s", "x/p.TestParent/sub: 6.0s > 5s", "x/p.TestSlow: 9.0s > 5s"}
	if strings.Join(v, "|") != strings.Join(want, "|") {
		t.Errorf("violations %q, want %q (parent, allowed, edge and package lines do not count)", v, want)
	}
	if _, err := slowTests(strings.NewReader("garbage\n"), 5, nil); err == nil {
		t.Error("input without test results must be an error, not a pass")
	}
}
