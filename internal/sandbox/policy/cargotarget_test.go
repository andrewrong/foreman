package policy

import (
	"os"
	"path/filepath"
	"testing"
)

// test:cargo-target-follows-short-tmpdir (task short-ram-root): a session with
// a short TMPDIR builds Rust into <TMPDIR>/cargo-target, like GOTMPDIR, so the
// target directory lands under tmp_root; without a short TMPDIR it stays in
// the run directory as before.
func TestCargoTargetFollowsShortTmpdir(t *testing.T) {
	f := newFixture(t)
	short := f.p("s")
	if err := os.MkdirAll(short, 0o700); err != nil {
		t.Fatal(err)
	}
	f.in.LangCaches = map[string]string{"CARGO_TARGET_DIR": "cargo-target", "CARGO_HOME": "cargo"}
	f.in.ShortTmp = short
	p := mustNew(t, f.in)
	env := p.Env()
	if got, _ := envValue(env, "CARGO_TARGET_DIR"); got != filepath.Join(short, "cargo-target") {
		t.Errorf("CARGO_TARGET_DIR = %q, want under the short TMPDIR %q", got, short)
	}
	if got, _ := envValue(env, "CARGO_HOME"); got != filepath.Join(f.in.RunTmp, "cargo") {
		t.Errorf("CARGO_HOME = %q, want it to stay in the run dir", got)
	}

	f.in.ShortTmp = ""
	p = mustNew(t, f.in)
	if got, _ := envValue(p.Env(), "CARGO_TARGET_DIR"); got != filepath.Join(f.in.RunTmp, "cargo-target") {
		t.Errorf("without a short dir CARGO_TARGET_DIR = %q, want it in RunTmp", got)
	}
}
