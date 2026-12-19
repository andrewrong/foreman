package policy

import "testing"

// test:xdg-runtime-dir-follows-run-tmpdir (D-545): pnpm 12 keeps its store
// operation lock under XDG_RUNTIME_DIR, else a fixed system temp path that
// the sandbox denies. The child environment points it at the session's own
// TMPDIR, and a credential cannot override it.
func TestXdgRuntimeDirFollowsRunTmpdir(t *testing.T) {
	f := newFixture(t)
	p := mustNew(t, f.in)
	env := p.Env()
	tmp, _ := envValue(env, "TMPDIR")
	if got, ok := envValue(env, "XDG_RUNTIME_DIR"); !ok || got != tmp {
		t.Errorf("XDG_RUNTIME_DIR = %q, want TMPDIR %q", got, tmp)
	}
	f.in.TestCreds = append(f.in.TestCreds, TestCred{Name: "XDG_RUNTIME_DIR", Value: "/elsewhere"})
	if _, err := New(f.in); err == nil {
		t.Error("a credential named XDG_RUNTIME_DIR was accepted")
	}
}
