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
