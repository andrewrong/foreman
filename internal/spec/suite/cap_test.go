package suite

import (
	"io/fs"
	"slices"
	"strings"
	"testing"
)

// D-735: an explicit parallelism above the share is lowered, one at or below it
// stays, and everything that is not a test runner is left alone.
func TestCapLowersExplicitParallelism(t *testing.T) {
	env := []string{"PATH=/bin", "FOREMAN_CPU_SHARE=3"}
	sh := func(s string) []string { return []string{"sh", "-c", s} }
	for _, c := range []struct{ in, want []string }{
		{[]string{"go", "test", "-p", "16", "-parallel=12", "./pkg"}, []string{"go", "test", "-p", "3", "-parallel=3", "./pkg"}},
		{[]string{"go", "test", "-p=2", "-count=1", "./pkg"}, []string{"go", "test", "-p=2", "-count=1", "./pkg"}},
		{[]string{"cargo", "test", "-j", "8", "--", "--test-threads=8"}, []string{"cargo", "test", "-j", "3", "--", "--test-threads=3"}},
		{[]string{"cargo", "test", "-j8", "--jobs=1", "--", "--test-threads", "1"}, []string{"cargo", "test", "-j3", "--jobs=1", "--", "--test-threads", "1"}},
		{[]string{"cargo", "nextest", "run", "--build-jobs", "9", "--test-threads", "9"}, []string{"cargo", "nextest", "run", "--build-jobs", "3", "--test-threads", "3"}},
		{[]string{"uv", "run", "pytest", "-n", "8"}, []string{"uv", "run", "pytest", "-n", "3"}},
		{[]string{"pytest", "-n8", "--numprocesses=2", "-n", "auto"}, []string{"pytest", "-n3", "--numprocesses=2", "-n", "auto"}},
		{sh("cd a && GOMAXPROCS=8 go test -p 8 ./x || exit 1; mkdir -p 8"), sh("cd a && GOMAXPROCS=3 go test -p 3 ./x || exit 1; mkdir -p 8")},
		{sh("RUST_TEST_THREADS=9 cargo test\npytest -n 9 | tee log"), sh("RUST_TEST_THREADS=3 cargo test\npytest -n 3 | tee log")},
		{[]string{"node", "--test", "a.test.js"}, []string{"node", "--test", "--test-concurrency=3", "a.test.js"}},
		{[]string{"tsx", "--test", "--test-concurrency=16", "a.test.ts"}, []string{"tsx", "--test", "--test-concurrency=3", "a.test.ts"}},
		{[]string{"npx", "tsx", "--test", "--test-concurrency", "2"}, []string{"npx", "tsx", "--test", "--test-concurrency", "2"}},
		{[]string{"node", "--test-concurrency", "9", "--test"}, []string{"node", "--test-concurrency", "3", "--test"}},
		{sh("exec npx tsx --test --test-force-exit $(ls tests/*.test.ts | grep -v x)"), sh("exec npx tsx --test --test-concurrency=3 --test-force-exit $(ls tests/*.test.ts | grep -v x)")},
		{sh("node --test --test-concurrency=${FOREMAN_CPU_SHARE:-0}"), sh("node --test --test-concurrency=${FOREMAN_CPU_SHARE:-0}")},
		{[]string{"npm", "test"}, []string{"npm", "test"}},
		{[]string{"node", "server.js"}, []string{"node", "server.js"}},
		{[]string{"make", "-j", "8", "test"}, []string{"make", "-j", "8", "test"}},
		{[]string{"go", "build", "-p", "8"}, []string{"go", "build", "-p", "8"}},
	} {
		in := slices.Clone(c.in)
		if got := Cap(c.in, env); !slices.Equal(got, c.want) {
			t.Errorf("Cap(%q) = %q, want %q", in, got, c.want)
		}
		if !slices.Equal(c.in, in) {
			t.Errorf("Cap changed its argument: %q", c.in)
		}
	}
	over := []string{"go", "test", "-p", "16"}
	if got := Cap(over, []string{"PATH=/bin"}); !slices.Equal(got, over) {
		t.Errorf("without a share: %q", got)
	}
}

// D-735: a node suite only a script reaches cannot be given the flag; it is
// named so the owner is told.
func TestScriptNodeSuiteNamed(t *testing.T) {
	for _, c := range []struct {
		argv         []string
		script, want string
	}{
		{[]string{"npm", "test"}, "node scripts/run-tests.mjs", "npm test"},
		{[]string{"sh", "-c", "tsc && pnpm run test"}, "tsx --test tests", "pnpm run test"},
		{[]string{"npm", "test"}, "vitest run", ""},
		{[]string{"npm", "test"}, "node --test --test-concurrency=${FOREMAN_CPU_SHARE:-0}", ""},
		{[]string{"bun", "test"}, "node --test", ""},
		{[]string{"node", "--test"}, "node --test", ""},
		{[]string{"npm", "run", "build"}, "node --test", ""},
	} {
		var got string
		NoteScriptNode(&got, c.argv, func(string) ([]byte, error) { return []byte(`{"scripts":{"test":"` + c.script + `"}}`), nil })
		if got != c.want {
			t.Errorf("%q with script %q = %q, want %q", c.argv, c.script, got, c.want)
		}
	}
}

// D-735: a variable that would raise a lower limit of the project's own cargo
// or nextest config is left out.
func TestCargoEnvKeepsLowerConfig(t *testing.T) {
	env := []string{"CARGO_HOME=/h", "CARGO_BUILD_JOBS=3", "RUST_TEST_THREADS=3", "NEXTEST_TEST_THREADS=3", "GOMAXPROCS=3"}
	for _, c := range []struct {
		files map[string]string
		gone  string
	}{
		{nil, ""},
		{map[string]string{"/r/.cargo/config.toml": "[build]\njobs = 1\n"}, "CARGO_BUILD_JOBS"},
		{map[string]string{"/r/sub/.cargo/config": "[build]\njobs = 8\n", "/r/.cargo/config.toml": "[build]\njobs = 1\n"}, ""},
		{map[string]string{"/h/config.toml": "[build]\njobs = -12\n"}, "CARGO_BUILD_JOBS"},
		{map[string]string{"/r/.cargo/config.toml": "[env]\nRUST_TEST_THREADS = \"1\"\n"}, "RUST_TEST_THREADS"},
		{map[string]string{"/r/.cargo/config.toml": "[env]\nRUST_TEST_THREADS = { value = \"2\" }\n"}, "RUST_TEST_THREADS"},
		{map[string]string{"/r/.config/nextest.toml": "[profile.default]\ntest-threads = 1\n"}, "NEXTEST_TEST_THREADS"},
	} {
		got := CargoEnv(env, "/r/sub", func(p string) ([]byte, error) {
			if s, ok := c.files[p]; ok {
				return []byte(s), nil
			}
			return nil, fs.ErrNotExist
		})
		want := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return c.gone != "" && strings.HasPrefix(kv, c.gone+"=") })
		if !slices.Equal(got, want) {
			t.Errorf("%v: env %q, want %q", c.files, got, want)
		}
	}
}
