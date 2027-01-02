package suite

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const piScript = "exec npx tsx --test $(ls tests/*.test.ts | grep -v -e /deploy.test.ts -e /notebooklm-report.test.ts)"

func TestSuiteRecognisedWholeCommands(t *testing.T) {
	nodeTests := []string{"tests/a.test.ts", "tests/b.test.ts", "tests/c.test.ts", "tests/d.test.ts", "tests/e.test.ts", "tests/deploy.test.ts"}
	whole := [][]string{
		{"go", "test", "./..."},
		{"/opt/go/bin/go", "test", "-count=1", "-vet=off", "./..."},
		{"npm", "test"}, {"pnpm", "run", "test"}, {"bun", "test"}, {"yarn", "test"},
		{"pytest"}, {"uv", "run", "--frozen", "pytest"}, {"python3", "-m", "pytest", "-q", "tests"},
		{"cargo", "test"}, {"cargo", "test", "--workspace", "--locked"},
		{"pnpm", "exec", "vitest", "run"}, {"npx", "jest"},
		{"node", "--test"},
		{"npx", "tsx", "--test", "tests/*.test.ts"},
		{"node", "--import", "tsx", "--test", "tests/**/*.test.ts"},
		append([]string{"npx", "tsx", "--test"}, nodeTests[:5]...),
		{"sh", "-c", piScript},
		{"sh", "-c", "npx tsc --noEmit && npm test"},
	}
	for _, argv := range whole {
		if !Whole(argv, nodeTests) {
			t.Errorf("not recognised as a whole suite: %q", argv)
		}
	}
	part := [][]string{
		{"go", "test", "./internal/a"}, {"go", "test", "-run", "TestX", "./..."}, {"go", "vet", "./..."},
		{"npx", "tsc", "--noEmit"}, {"npm", "run", "check:secrets"}, {"npm", "ci"},
		{"uv", "run", "--frozen", "pytest", "tests/test_a.py"}, {"pytest", "-k", "name"}, {"uv", "run", "ruff", "check", "."},
		{"cargo", "test", "-p", "core"}, {"cargo", "clippy", "--workspace", "--all-targets"}, {"cargo", "test", "--workspace", "parse"},
		{"pnpm", "exec", "vitest", "related", "--run", "a.ts"},
		{"npx", "tsx", "--test", "tests/a.test.ts"}, {"npx", "tsx", "--test", "tests/a*.test.ts"},
		{"sh", "-c", "npx tsx --test $(git diff --name-only -- tests)"},
		{"gitleaks", "git", "."},
	}
	for _, argv := range part {
		if Whole(argv, nodeTests) {
			t.Errorf("wrongly recognised as a whole suite: %q", argv)
		}
	}
}

func input(changed []string, files map[string]string) Input {
	var all []string
	for f := range files {
		all = append(all, f)
	}
	return Input{Files: all, Changed: changed, Scratch: "/scratch",
		Read: func(p string) ([]byte, error) {
			if v, ok := files[p]; ok {
				return []byte(v), nil
			}
			return nil, errors.New("no file " + p)
		},
		Run: func([]string) ([]byte, error) { return nil, errors.New("no tool") },
	}
}

func lines(cmds [][]string) []string {
	var out []string
	for _, c := range cmds {
		out = append(out, strings.Join(c, " "))
	}
	return out
}

func TestSuiteSessionRelatedTests(t *testing.T) {
	session := func(argv []string, in Input) []string {
		cmds, _ := Session(argv, in)
		for i := range cmds {
			cmds[i] = Cap(cmds[i], []string{"FOREMAN_CPU_SHARE=3"}) // as it runs (D-735)
		}
		return lines(cmds)
	}
	check := func(name string, got, want []string) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", name, got, want)
		}
	}
	gofiles := map[string]string{"go.mod": "", "a/a.go": "", "b/b_test.go": "", "c/c.go": ""}
	check("go", session([]string{"go", "test", "-count=1", "./..."}, input([]string{"a/a.go", "b/b_test.go", "gone/x.go"}, gofiles)),
		[]string{"go test -count=1 ./a ./b"})

	rs := map[string]string{"Cargo.toml": "[workspace]\n", "core/Cargo.toml": "[package]\nname = \"core\"\n", "core/src/lib.rs": "",
		"cli/Cargo.toml": "[package]\nname = \"cli\"\n", "cli/src/main.rs": ""}
	check("rust", session([]string{"cargo", "test", "--workspace", "--locked"}, input([]string{"core/src/lib.rs"}, rs)),
		[]string{"cargo test --locked -p core"})

	py := map[string]string{"pkg/m.py": "", "pkg/n.py": "", "tests/test_m.py": "", "tests/test_other.py": "", "tests/test_new.py": ""}
	in := input([]string{"pkg/n.py", "tests/test_new.py"}, py)
	var ran []string
	in.Run = func(argv []string) ([]byte, error) {
		ran = append(ran, strings.Join(argv, " "))
		return []byte(`{"tests/test_m.py":["pkg/m.py"],"pkg/m.py":["pkg/n.py"],"tests/test_other.py":[]}`), nil
	}
	check("python graph", session([]string{"uv", "run", "--frozen", "pytest"}, in),
		[]string{"uv run --frozen pytest tests/test_m.py tests/test_new.py"})
	check("python graph command", ran, []string{"uv run --frozen ruff analyze graph --direction dependencies ."})
	check("python without ruff", session([]string{"uv", "run", "--frozen", "pytest"}, input([]string{"pkg/n.py", "tests/test_new.py"}, py)),
		[]string{"uv run --frozen pytest tests/test_new.py"})

	ts := map[string]string{"package.json": `{}`, "src/x.ts": "", "tests/a.test.ts": "", "tests/b.test.ts": "", "tests/c.test.ts": "", "tests/deploy.test.ts": ""}
	in = input([]string{"src/x.ts", "tests/c.test.ts"}, ts)
	in.Run = func(argv []string) ([]byte, error) {
		if !strings.HasPrefix(strings.Join(argv, " "), "npx --no-install esbuild tests/a.test.ts tests/b.test.ts tests/c.test.ts --bundle") {
			t.Errorf("esbuild argv %q", argv)
		}
		ts["/scratch/esbuild-meta.json"] = `{"outputs":{
			"o/a.js":{"entryPoint":"tests/a.test.ts","inputs":{"tests/a.test.ts":{},"src/x.ts":{}}},
			"o/b.js":{"entryPoint":"tests/b.test.ts","inputs":{"tests/b.test.ts":{}}}}}`
		return nil, nil
	}
	// The command of pi-agent-lab: its exclusions stay excluded, tsc stays.
	check("node metafile", session([]string{"sh", "-c", "npx tsc --noEmit && " + piScript}, in),
		[]string{"sh -c npx tsc --noEmit", "npx tsx --test --test-concurrency=3 tests/a.test.ts tests/c.test.ts"})
	check("node without esbuild", session([]string{"sh", "-c", piScript}, input([]string{"src/x.ts", "tests/c.test.ts", "tests/deploy.test.ts"}, ts)),
		[]string{"npx tsx --test --test-concurrency=3 tests/c.test.ts"})

	// A file named by new URL("..", import.meta.url), read as text or imported
	// through a variable, counts like an import, with its own imports.
	byURL := map[string]string{"ext/index.ts": "", "ext/entry.ts": `import "../src/deep.js"`, "src/deep.ts": "",
		"tests/read.test.ts":      `readFileSync(new URL("../ext/index.ts", import.meta.url), "utf8")`,
		"tests/dynamic.test.ts":   `import "./fixtures/load.js"`,
		"tests/fixtures/load.ts":  "const url = new URL(\n  '../../ext/entry.ts',\n  import.meta.url,\n).href; await import(url)",
		"tests/unrelated.test.ts": `new URL("../docs/none.md", import.meta.url)`}
	in = input([]string{"ext/index.ts", "src/deep.ts"}, byURL)
	var entries []string
	in.Run = func(argv []string) ([]byte, error) {
		at := slices.Index(argv, "--bundle")
		entries = append(entries, strings.Join(argv[3:at], " "))
		out := `{"outputs":{"o/d.js":{"entryPoint":"tests/dynamic.test.ts","inputs":{"tests/dynamic.test.ts":{},"tests/fixtures/load.ts":{}}}}}`
		if len(entries) > 1 {
			out = `{"outputs":{"o/e.js":{"entryPoint":"ext/entry.ts","inputs":{"ext/entry.ts":{},"src/deep.ts":{}}}}}`
		}
		byURL["/scratch/esbuild-meta.json"] = out
		return nil, nil
	}
	check("node URL literals", session([]string{"npx", "tsx", "--test"}, in),
		[]string{"npx tsx --test --test-concurrency=3 tests/dynamic.test.ts tests/read.test.ts"})
	check("node URL targets are analysed", entries[1:], []string{"ext/entry.ts ext/index.ts"})

	for own, want := range map[string]string{"1": "1", "16": "3"} {
		check("node own concurrency "+own, session([]string{"npx", "tsx", "--test", "--test-concurrency=" + own}, input([]string{"tests/c.test.ts"}, ts)),
			[]string{"npx tsx --test --test-concurrency=" + want + " tests/c.test.ts"})
	}

	ts["package.json"] = `{"scripts":{"test":"node --test"}}`
	check("npm test runs node", session([]string{"npm", "test"}, input([]string{"tests/b.test.ts"}, ts)),
		[]string{"node --test --test-concurrency=3 tests/b.test.ts"})
	ts["package.json"] = `{"scripts":{"test":"vitest run"}}`
	check("npm test runs vitest", session([]string{"npm", "test"}, input([]string{"src/x.ts"}, ts)),
		[]string{"npx vitest related --run --passWithNoTests src/x.ts"})
	check("vitest full", session([]string{"pnpm", "exec", "vitest", "run"}, input([]string{"src/x.ts"}, ts)),
		[]string{"pnpm exec vitest related --run --passWithNoTests src/x.ts"})
	check("nothing related", session([]string{"go", "test", "./..."}, input([]string{"README.md"}, gofiles)), nil)
	check("not a suite", session([]string{"go", "vet", "./..."}, input(nil, gofiles)), []string{"go vet ./..."})
	if _, dropped := Session([]string{"go", "test", "./..."}, input(nil, gofiles)); !dropped {
		t.Error("a dropped suite must be reported")
	}
}

func TestSuiteKeyTellsRunsApart(t *testing.T) {
	base := Key(".", []string{"go", "test", "./..."}, "tools")
	if base != Key(".", []string{"go", "test", "./..."}, "tools") {
		t.Error("the same run has two keys")
	}
	for name, k := range map[string]string{
		"directory": Key("web", []string{"go", "test", "./..."}, "tools"),
		"command":   Key(".", []string{"go", "test", "-race", "./..."}, "tools"),
		"arguments": Key(".", []string{"go", "test ./..."}, "tools"),
		"tools":     Key(".", []string{"go", "test", "./..."}, "tools2"),
	} {
		if k == base {
			t.Errorf("another %s has the same key", name)
		}
	}
}
