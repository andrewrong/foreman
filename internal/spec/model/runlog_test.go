package model

import (
	"os"
	"reflect"
	"testing"
)

func runnerLog(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// test:acceptance-js-selector-parse (D-644): -t and --testNamePattern of a
// vitest or jest command are read directly and behind the usual launchers, and
// named with the other selectors; other programs' -t is not.
func TestAcceptanceJsSelectorParse(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string][]string{
		"vitest run -t 'adds numbers'":                             {"adds numbers"},
		"npx vitest run src/a.test.ts --testNamePattern=adds":      {"adds"},
		`npx --no-install vitest run --testNamePattern "a b"`:      {"a b"},
		"pnpm vitest run -t=adds":                                  {"adds"},
		"cd web && pnpm exec vitest run -t adds 2>&1":              {"adds"},
		"pnpm --dir web exec vitest run -t adds":                   {"adds"},
		"pnpm -C web vitest run -t adds":                           {"adds"},
		"npm exec -- vitest run -t adds":                           {"adds"},
		"yarn vitest run -t adds":                                  {"adds"},
		"CI=1 mise exec -- ./node_modules/.bin/vitest run -t adds": {"adds"},
		"(cd web && npx jest -t adds)":                             {"adds"},
		"vitest run -t one && jest -t two":                         {"one", "two"},
		"vitest run src/a.test.ts":                                 nil,
		"echo vitest -t adds":                                      nil,
		"pnpm exec playwright test -t adds":                        nil,
		"docker build -t vitest .":                                 nil,
		"npx vitest run -t":                                        nil,
	} {
		if got := SelectedTests(cmd); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %q, want %q", cmd, got, want)
		}
	}
}

// test:acceptance-js-no-test-ran-output (D-644): real vitest and jest output
// says whether a name-selected run executed any test; only a summary that
// shows none ran is a finding, and unreadable output is left to the exit code.
func TestAcceptanceJsNoTestRanOutput(t *testing.T) {
	t.Parallel()
	const cmd = "npx vitest run -t ghost"
	for name, none := range map[string]bool{
		"vitest-skipped": true, "vitest-skipped-color": true, "vitest-todo": true,
		"jest-skipped": true, "jest-skipped-color": true,
		"vitest-matched": false, "vitest-matched-color": false, "vitest-failed": false,
		"vitest-expected-fail": false, "jest-matched": false,
	} {
		var want []string
		if none {
			want = []string{"ghost"}
		}
		if got := NoJSTestRan(cmd, runnerLog(t, name)); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	skipped, matched := runnerLog(t, "vitest-skipped"), runnerLog(t, "vitest-matched")
	for name, log := range map[string]string{
		"no summary (json reporter)": "JSON report written to output.json\n",
		"one of two runs matched":    skipped + matched,
		"empty":                      "",
	} {
		if got := NoJSTestRan(cmd, log); got != nil {
			t.Errorf("%s: %q, want no finding", name, got)
		}
	}
	if got := NoJSTestRan("npx vitest run", skipped); got != nil {
		t.Errorf("a command that selects no name: %q", got)
	}
	for cmd, want := range map[string]string{ // the go finding shares the entry point
		"go test ./... -run TestGhost": "-run", "npx vitest run -t ghost": "-t", "go test ./...": "",
	} {
		flag, miss := Unmatched(cmd, skipped)
		if (want == "") != (len(miss) == 0) || (want != "" && flag != want) {
			t.Errorf("%q: flag %q miss %q, want flag %q", cmd, flag, miss, want)
		}
	}
}
