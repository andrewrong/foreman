package policy

import "testing"

// test:sandbox-exports-cpu-share (D-730): every sandboxed process gets the CPU
// share as FOREMAN_CPU_SHARE, equal to GOMAXPROCS and VITEST_MAX_WORKERS, so a
// project's test script can cap a runner that has no variable of its own. No
// budget sets nothing, and a credential cannot override it.
func TestSandboxExportsCpuShare(t *testing.T) {
	f := newFixture(t)
	f.in.GoMaxProcs = 6
	f.in.Machine = func() (int, float64) { return 8, 4.5 } // floor(8-4.5) = 3
	e := mustNew(t, f.in).Env()
	for _, name := range []string{"FOREMAN_CPU_SHARE", "GOMAXPROCS", "VITEST_MAX_WORKERS"} {
		if got, ok := envValue(e, name); !ok || got != "3" {
			t.Errorf("%s = %q (set %v), want 3", name, got, ok)
		}
	}
	f.in.GoMaxProcs = 0
	if got, ok := envValue(mustNew(t, f.in).Env(), "FOREMAN_CPU_SHARE"); ok {
		t.Errorf("FOREMAN_CPU_SHARE = %q without a budget", got)
	}
	f.in.TestCreds = append(f.in.TestCreds, TestCred{Name: "FOREMAN_CPU_SHARE", Value: "64"})
	if _, err := New(f.in); err == nil {
		t.Error("a credential named FOREMAN_CPU_SHARE was accepted")
	}
}
