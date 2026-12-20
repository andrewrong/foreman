package policy

import "testing"

// test:pnpm-verify-deps-before-run-off (D-562): pnpm 12 installs by itself
// before `pnpm exec` and friends when node_modules looks out of sync with its
// state file, which a linked warm node_modules always does (the state names the
// warm checkout's paths); in the sandbox that install is refused (EPERM on the
// shim write). The child environment turns the check off in pnpm 12's own
// spelling (pnpm 12 ignores npm_config_ for it), and a credential cannot undo it.
func TestPnpmVerifyDepsBeforeRunOff(t *testing.T) {
	f := newFixture(t)
	p := mustNew(t, f.in)
	if got, ok := envValue(p.Env(), "pnpm_config_verify_deps_before_run"); !ok || got != "false" {
		t.Errorf("pnpm_config_verify_deps_before_run = %q (set %v), want false", got, ok)
	}
	f.in.TestCreds = append(f.in.TestCreds, TestCred{Name: "pnpm_config_verify_deps_before_run", Value: "install"})
	if _, err := New(f.in); err == nil {
		t.Error("a credential named pnpm_config_verify_deps_before_run was accepted")
	}
}
