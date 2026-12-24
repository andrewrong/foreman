package policy

import "testing"

// test:js-test-workers-follow-cpu-budget (D-607): vitest sizes its worker pool
// from the core count, so a project's web tests used ~7 cores while Go was
// held to l0_budget.gomaxprocs. The same budget reaches JS runners as
// VITEST_MAX_WORKERS (read by vitest 5 after config resolution, so it wins
// over the project's config); no budget sets nothing, and a credential cannot
// override it.
func TestJsTestWorkersFollowCpuBudget(t *testing.T) {
	f := newFixture(t)
	f.in.GoMaxProcs = 3
	if got, ok := envValue(mustNew(t, f.in).Env(), "VITEST_MAX_WORKERS"); !ok || got != "3" {
		t.Errorf("VITEST_MAX_WORKERS = %q (set %v), want 3", got, ok)
	}
	f.in.GoMaxProcs = 0
	if got, ok := envValue(mustNew(t, f.in).Env(), "VITEST_MAX_WORKERS"); ok {
		t.Errorf("VITEST_MAX_WORKERS = %q without a budget", got)
	}
	f.in.TestCreds = append(f.in.TestCreds, TestCred{Name: "VITEST_MAX_WORKERS", Value: "64"})
	if _, err := New(f.in); err == nil {
		t.Error("a credential named VITEST_MAX_WORKERS was accepted")
	}
}

// test:sandbox-cpu-share-adapts-to-load (D-614): the share of CPUs a sandboxed
// process gets (GOMAXPROCS and VITEST_MAX_WORKERS) follows the machine's free
// cores at the moment the environment is built, bounded above by the
// configured value and never below 1.
func TestSandboxCpuShareAdaptsToLoad(t *testing.T) {
	load := 0.0
	ncpu := 8
	f := newFixture(t)
	f.in.GoMaxProcs = 6
	f.in.Machine = func() (int, float64) { return ncpu, load }
	env := func() (string, string) {
		e := mustNew(t, f.in).Env()
		g, _ := envValue(e, "GOMAXPROCS")
		v, _ := envValue(e, "VITEST_MAX_WORKERS")
		return g, v
	}
	for _, c := range []struct {
		ncpu int
		load float64
		want string
	}{
		{8, 0.2, "6"}, // idle: the configured value is the ceiling
		{8, 3.5, "4"}, // floor(8-3.5)
		{8, 7.4, "1"}, // floor(0.6) = 0 -> 1
		{8, 30, "1"},  // overloaded: never 0 or negative
		{4, 0.0, "4"}, // fewer cores than the configured value
	} {
		ncpu, load = c.ncpu, c.load
		if g, v := env(); g != c.want || v != c.want {
			t.Errorf("ncpu=%d load=%.1f: GOMAXPROCS=%q VITEST_MAX_WORKERS=%q, want %s", c.ncpu, c.load, g, v, c.want)
		}
	}
	f.in.GoMaxProcs = 0
	if g, ok := envValue(mustNew(t, f.in).Env(), "GOMAXPROCS"); ok {
		t.Errorf("GOMAXPROCS = %q without a budget", g)
	}
}

// Without a reader the configured value is used as is (D-607 behaviour).
func TestSandboxCpuShareStaticWithoutReader(t *testing.T) {
	f := newFixture(t)
	f.in.GoMaxProcs = 3
	if g, _ := envValue(mustNew(t, f.in).Env(), "GOMAXPROCS"); g != "3" {
		t.Errorf("GOMAXPROCS = %q, want 3", g)
	}
}
