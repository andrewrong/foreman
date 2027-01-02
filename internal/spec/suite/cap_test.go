package suite

import (
	"slices"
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
