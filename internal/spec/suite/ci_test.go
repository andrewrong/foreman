package suite

import (
	"slices"
	"strings"
	"testing"
)

func workflow(on, job string) map[string]string {
	return map[string]string{".github/workflows/ci.yml": "name: CI\non:" + on + "\njobs:\n  unit:\n    runs-on: x\n" + job}
}

func runStep(cmd string) string {
	return "    steps:\n      - uses: actions/checkout@v4\n      - run: " + cmd + "\n"
}

const goAll = "go test ./" + "..."

// D-732: a whole suite is left to CI only when a pull_request job without
// filters or conditions runs a suite at least as wide in the same directory.
func TestCiProof(t *testing.T) {
	t.Parallel()
	goSuite := []string{"go", "test", "./..."}
	run := runStep(goAll)
	proven := map[string]map[string]string{
		"string trigger":   workflow(" pull_request", run),
		"list trigger":     workflow(" [push, pull_request]", run),
		"path filter":      workflow("\n  pull_request:\n    paths: ['**', 'docs/**']", run),
		"multi line":       workflow(" pull_request", "    steps:\n      - run: |\n          go mod download\n          "+goAll+"\n"),
		"wider flags":      workflow(" pull_request", runStep("go test -race -count=1 ./"+"...")),
		"named job":        {"ci.yml": "on: pull_request\njobs:\n  x:\n    name: unit\n" + run},
		"workflow is job":  {"ci.yml": "name: unit\non: pull_request\njobs:\n  unit:\n" + run},
		"needs plain job":  workflow(" pull_request", "    needs: lint\n"+run+"  lint:\n    steps:\n      - run: make lint\n"),
		"default work dir": {"ci.yml": "on: pull_request\ndefaults:\n  run:\n    working-directory: .\njobs:\n  unit:\n" + run},
	}
	for name, wf := range proven {
		jobs, why := Prove(wf).Cover(".", goSuite, nil, []string{"a.go"}, nil)
		if why != "" || !slices.Equal(jobs, []string{"unit"}) {
			t.Errorf("%s: jobs %v, reason %q", name, jobs, why)
		}
	}
	unproven := map[string]map[string]string{
		"no workflow":       nil,
		"push only":         workflow(" push", run),
		"target":            workflow(" pull_request_target", run),
		"branches":          workflow("\n  pull_request:\n    branches: [main]", run),
		"types":             workflow("\n  pull_request:\n    types: [opened]", run),
		"paths ignore":      workflow("\n  pull_request:\n    paths-ignore: ['docs/**']", run),
		"paths narrow":      workflow("\n  pull_request:\n    paths: ['src/**']", run),
		"paths negated":     workflow("\n  pull_request:\n    paths: ['**', '!a/**']", run),
		"job if":            workflow(" pull_request", "    if: github.actor != 'x'\n"+run),
		"step if":           workflow(" pull_request", "    steps:\n      - if: always()\n        run: "+goAll+"\n"),
		"job continue":      workflow(" pull_request", "    continue-on-error: true\n"+run),
		"step continue":     workflow(" pull_request", "    steps:\n      - continue-on-error: true\n        run: "+goAll+"\n"),
		"matrix":            workflow(" pull_request", "    strategy:\n      matrix:\n        v: [1, 2]\n"+run),
		"reusable":          workflow(" pull_request", "    uses: ./.github/workflows/test.yml\n"),
		"skippable need":    workflow(" pull_request", "    needs: [pre]\n"+run+"  pre:\n    if: false\n    steps:\n      - run: make\n"),
		"job twice":         {"a.yml": "on: pull_request\njobs:\n  unit:\n" + run, "b.yml": "on: push\njobs:\n  unit:\n    steps:\n      - run: make\n"},
		"other workflow":    {"a.yml": "on: pull_request\njobs:\n  unit:\n" + run, "b.yml": "name: unit\non: push\njobs:\n  x:\n    steps:\n      - run: make\n"},
		"expression name":   workflow(" pull_request", "    name: unit ${{ github.ref }}\n"+run),
		"script":            workflow(" pull_request", runStep("make test")),
		"or true":           workflow(" pull_request", runStep(goAll+" || true")),
		"piped":             workflow(" pull_request", runStep(goAll+" | tee log")),
		"set plus e":        workflow(" pull_request", runStep("\"set +e; "+goAll+"; echo\"")),
		"conditional shell": workflow(" pull_request", runStep("if [ -f x ]; then "+goAll+"; fi")),
		"heredoc":           workflow(" pull_request", "    steps:\n      - run: |\n          cat <<X\n          "+goAll+"\n          X\n"),
		"custom shell":      workflow(" pull_request", "    steps:\n      - shell: pwsh\n        run: "+goAll+"\n"),
		"short":             workflow(" pull_request", runStep("go test -short ./"+"...")),
		"env narrows":       workflow(" pull_request", "    env:\n      GOFLAGS: -short\n"+run),
		"inline env":        workflow(" pull_request", runStep("GOFLAGS=-short "+goAll)),
		"other ref":         workflow(" pull_request", "    steps:\n      - uses: actions/checkout@v4\n        with:\n          ref: main\n      - run: "+goAll+"\n"),
		"other dir":         workflow(" pull_request", "    steps:\n      - run: "+goAll+"\n        working-directory: tools\n"),
		"one package":       workflow(" pull_request", runStep("go test ./a")),
	}
	for name, wf := range unproven {
		jobs, why := Prove(wf).Cover(".", goSuite, nil, []string{"a.go"}, nil)
		if why == "" || len(jobs) != 0 {
			t.Errorf("%s: proven by %v", name, jobs)
		} else if !strings.Contains(why, goAll) {
			t.Errorf("%s: the reason does not name the command: %q", name, why)
		}
	}
	// A local suite wider than CI's, or one that cannot be taken apart, stays local.
	wf := workflow(" pull_request", "    steps:\n      - run: "+goAll+"\n      - run: cargo test\n")
	for _, local := range [][]string{{"go", "test", "-tags=integration", "./..."}, {"cargo", "test", "--workspace"},
		{"sh", "-c", goAll + " || make x"}, {"sh", "-c", "cd web && " + goAll}} {
		if jobs, why := Prove(wf).Cover(".", local, nil, nil, nil); why == "" {
			t.Errorf("%v: proven by %v", local, jobs)
		}
	}
	// --all-targets leaves the doc tests out.
	if jobs, why := Prove(workflow(" pull_request", runStep("cargo test --all-targets"))).Cover(".", []string{"cargo", "test"}, nil, nil, nil); why == "" {
		t.Errorf("doc tests: proven by %v", jobs)
	}
	// A command without a whole suite is neither proven nor reported.
	if jobs, why := Prove(nil).Cover(".", []string{"go", "vet", "./..."}, nil, nil, nil); jobs != nil || why != "" {
		t.Errorf("vet: %v %q", jobs, why)
	}
	// A subdirectory root, by working-directory and by cd; a path filter that
	// the change does not match leaves the job out of the pull request.
	for _, job := range []string{"    defaults:\n      run:\n        working-directory: web\n    steps:\n      - run: npm test\n", runStep("cd web && npm ci && npm test")} {
		p := Prove(workflow("\n  pull_request:\n    paths: ['web/**']", job))
		if jobs, why := p.Cover("web", []string{"npm", "test"}, nil, []string{"web/a.ts"}, nil); why != "" || len(jobs) != 1 {
			t.Errorf("web: %v %q", jobs, why)
		}
		if _, why := p.Cover("web", []string{"npm", "test"}, nil, []string{"README.md"}, nil); why == "" {
			t.Error("web: proven for a change its path filter skips")
		}
	}
}

// D-732: Go, node, Python and Rust take the same steps: the suite leaves the
// command, the related tests and the other commands stay, and one CI job is
// required.
func TestCiProofFourLanguages(t *testing.T) {
	t.Parallel()
	for _, l := range []struct {
		lang, ci, lint string
		files, changed []string
		related        string
	}{
		{"go", goAll, "go vet ./a", []string{"go.mod", "a/a.go", "a/a_test.go"}, []string{"a/a_test.go"}, "go test ./a"},
		{"node", "npx vitest run", "npx tsc --noEmit", []string{"a.ts", "a.test.ts"}, []string{"a.test.ts"}, "npx vitest related --run --passWithNoTests a.test.ts"},
		{"python", "uv run pytest", "uv run ruff check", []string{"tests/test_a.py"}, []string{"tests/test_a.py"}, "uv run pytest tests/test_a.py"},
		{"rust", "cargo test --workspace", "cargo clippy", []string{"Cargo.toml", "src/lib.rs"}, []string{"src/lib.rs"}, "cargo test -p core"},
	} {
		argv := []string{"sh", "-c", l.lint + " && " + l.ci}
		jobs, why := Prove(workflow(" pull_request", runStep(l.ci))).Cover(".", argv, l.files, l.changed, nil)
		cmds, dropped := Session(argv, Input{Files: l.files, Changed: l.changed,
			Read: func(string) ([]byte, error) { return []byte("[package]\nname = \"core\"\n"), nil },
			Run:  func([]string) ([]byte, error) { return []byte("{}"), nil }})
		var got []string
		suites := 0
		for _, c := range cmds {
			got = append(got, strings.Join(c, " "))
			if Whole(c, l.files) {
				suites++
			}
		}
		if why != "" || !slices.Equal(jobs, []string{"unit"}) || !dropped || suites != 0 || !slices.Equal(got, []string{"sh -c " + l.lint, l.related}) {
			t.Errorf("%s: jobs %v reason %q suites %d commands %q", l.lang, jobs, why, suites, got)
		}
	}
}

// D-732: the tests CI named as failing are tested again by the next round.
func TestForcedTests(t *testing.T) {
	t.Parallel()
	files := []string{"a/a_test.go", "b/b_test.go", "tests/test_a.py", "web/x.test.ts", "web/y.test.ts", "core/src/lib.rs", "other/src/lib.rs"}
	content := map[string]string{"b/b_test.go": "func TestBee(t *testing.T) {}", "web/y.test.ts": "test('adds numbers', () => {})", "core/src/lib.rs": "#[test]\nfn parses_empty() {}"}
	got := Forced([]string{"TestBee/sub", "tests/test_a.py::test_x", "/__w/r/r/web/x.test.ts::nope", "adds numbers", "parser::tests::parses_empty", "unknown"},
		files, func(p string) ([]byte, error) { return []byte(content[p]), nil })
	want := []string{"b/b_test.go", "core/src/lib.rs", "tests/test_a.py", "web/x.test.ts", "web/y.test.ts"}
	if !slices.Equal(got, want) {
		t.Errorf("forced files %v, want %v", got, want)
	}
}

// D-732: a [[ci]] row declaring one step equivalent to the local suite command
// proves it, under the same trigger and condition rules as a recognised step.
func TestCiProofByDeclaredStep(t *testing.T) {
	t.Parallel()
	local := []string{"sh", "-c", "exec npx tsx --test $(ls tests/*.test.ts | grep -v -e /deploy.test.ts)"}
	row := Row{Workflow: "ci.yml", Job: "unit", Step: "Tests", Argv: [][]string{local}}
	files := []string{"tests/a.test.ts", "tests/b.test.ts"}
	named := "    steps:\n      - run: npm ci\n      - name: Tests\n        run: npm test\n"
	jobs, why := Prove(workflow(" pull_request", named), row).Cover(".", local, files, []string{"src/a.ts"}, nil)
	if why != "" || !slices.Equal(jobs, []string{"unit"}) {
		t.Errorf("declared step: jobs %v, reason %q", jobs, why)
	}
	number, other, missing := row, row, row
	number.Step, other.Argv, missing.Step = "#2", [][]string{{"npx", "tsc"}}, "Unit tests"
	if _, why := Prove(workflow(" pull_request", named), number).Cover(".", local, files, nil, nil); why != "" {
		t.Errorf("step by number: %q", why)
	}
	for name, c := range map[string]struct {
		on, job string
		row     Row
	}{
		"no row":          {" pull_request", named, Row{}},
		"other command":   {" pull_request", named, other},
		"no such step":    {" pull_request", named, missing},
		"two steps":       {" pull_request", named + "      - name: Tests\n        run: echo\n", row},
		"push only":       {" push", named, row},
		"branch filter":   {"\n  pull_request:\n    branches: [main]", named, row},
		"job if":          {" pull_request", "    if: false\n" + named, row},
		"step if":         {" pull_request", "    steps:\n      - name: Tests\n        if: false\n        run: npm test\n", row},
		"step continue":   {" pull_request", "    steps:\n      - name: Tests\n        continue-on-error: true\n        run: npm test\n", row},
		"or true":         {" pull_request", "    steps:\n      - name: Tests\n        run: npm test || true\n", row},
		"piped":           {" pull_request", "    steps:\n      - name: Tests\n        run: npm test | tee log\n", row},
		"no run":          {" pull_request", "    steps:\n      - name: Tests\n        uses: x/test@v1\n", row},
		"other directory": {" pull_request", "    steps:\n      - name: Tests\n        working-directory: web\n        run: npm test\n", row},
	} {
		if jobs, why := Prove(workflow(c.on, c.job), c.row).Cover(".", local, files, nil, nil); why == "" {
			t.Errorf("%s: proven by %v", name, jobs)
		}
	}
	// A declaration makes no suite of a command that is not a whole one.
	one := []string{"npx", "tsx", "--test", "tests/a.test.ts"}
	row.Argv = [][]string{one}
	if jobs, why := Prove(workflow(" pull_request", named), row).Cover(".", one, files, nil, nil); jobs != nil || why != "" {
		t.Errorf("one file: jobs %v, reason %q", jobs, why)
	}
}

// D-732: a change to the scripts a CI step goes through to the tests can shrink
// what CI runs, so that change is not proven by it.
func TestCiProofIndirection(t *testing.T) {
	t.Parallel()
	local := []string{"npx", "tsx", "--test", "tests/*.test.ts"}
	files := []string{"tests/a.test.ts"}
	row := Row{Workflow: "ci.yml", Job: "unit", Step: "#1", Argv: [][]string{local}}
	before := `{"dependencies":{"a":"1"},"scripts":{"test":"node scripts/run.mjs","lint":"sh scripts/lint.sh"}}`
	for name, c := range map[string]struct {
		run, after string
		changed    []string
		holds      bool
	}{
		"source only":         {"npm test", before, []string{"src/a.ts", "tests/a.test.ts"}, true},
		"dependency":          {"npm test", strings.Replace(before, `"1"`, `"2"`, 1), []string{"package.json"}, true},
		"scripts":             {"npm test", strings.Replace(before, "run.mjs", "run.mjs tests/a.test.ts", 1), []string{"package.json"}, false},
		"called file":         {"npm test", before, []string{"scripts/run.mjs"}, false},
		"run name":            {"npm run test", before, []string{"scripts/run.mjs"}, false},
		"another script file": {"npm test", before, []string{"scripts/lint.sh"}, true},
		"shell script":        {"sh scripts/test.sh", before, []string{"scripts/test.sh"}, false},
		"makefile":            {"make test", before, []string{"Makefile"}, false},
		"unreadable package":  {"pnpm test", "{", []string{"package.json"}, false},
	} {
		wf := workflow(" pull_request", "    steps:\n      - run: "+c.run+"\n")
		at := func(p string) (string, string) {
			if p != "package.json" {
				t.Errorf("%s: read %s", name, p)
			}
			return before, c.after
		}
		jobs, why := Prove(wf, row).Cover(".", local, files, c.changed, at)
		if (why == "") != c.holds {
			t.Errorf("%s: jobs %v, reason %q, want holds %v", name, jobs, why, c.holds)
		}
	}
}
