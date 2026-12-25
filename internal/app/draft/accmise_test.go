package draft

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/rehearse"
)

// test:draft-check-mise-trust-without-home-write (D-618): a requirement window
// cannot write under the user's home, and mise writes its trust record below
// its state directory. The check points the state directory into the checkout
// (the owner's MISE_STATE_DIR is stripped with the other MISE_* variables), so
// the command runs; the fake mise fails like the real one when the trust
// directory cannot be made.
func TestDraftCheckMiseTrustWithoutHomeWrite(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	bin := t.TempDir()
	fake := filepath.Join(bin, "mise")
	const script = "#!/bin/sh\n" +
		"state=${MISE_STATE_DIR:-$HOME/.local/state/mise}\n" +
		"mkdir -p \"$state/trusted-configs\" 2>/dev/null || { echo 'mise ERROR failed to ln -sf: Operation not permitted' >&2; exit 1; }\n" +
		"shift 2\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	notDir := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(notDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.acc.LookMise = func() (string, error) { return fake, nil }
	f.acc.Exec = rehearse.DefaultAcc().Exec
	f.acc.Environ = func() []string {
		return []string{"PATH=/usr/bin:/bin", "HOME=" + notDir, "MISE_STATE_DIR=" + notDir}
	}
	code, out, _ := f.check(t, accDraft(t, "exit 0"))
	if code != 0 || !strings.Contains(out, "passes on the base branch") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

// test:draft-check-env-build-failure-could-not-run (D-618): when mise fails
// before the command starts, the probe `mise exec -- true` exits non-zero (the
// mechanism, whatever mise says), and the check reports "could not run" with
// mise's first line and a non-zero exit, never "fails on the base branch"; no
// acceptance command is started.
func TestDraftCheckEnvBuildFailureCouldNotRun(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	f.results["true"] = accResult{out: "unexpected hiccup 42\nsecond line\n", exit: 1}
	const cmd = "go test ./..."
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 1 {
		t.Errorf("code %d, want 1; stdout %q", code, out)
	}
	if !strings.Contains(out, "could not run") || !strings.Contains(out, "unexpected hiccup 42") {
		t.Errorf("reason not reported: %q", out)
	}
	if strings.Contains(out, "fails on the base branch") {
		t.Errorf("an environment failure must not be a base-branch failure: %q", out)
	}
	if _, ran := f.callFor(cmd); ran {
		t.Errorf("the command must not start: %+v", f.calls)
	}
}

// fakeInstalledMise writes a mise that behaves like the real one in a
// requirement window for a project pinning a tool that is on the host but not
// resolvable there: with auto-install on it tries to install (a write the
// window refuses) and exits 1; with MISE_OFFLINE=1 and MISE_AUTO_INSTALL=0 it
// only warns and runs the command. `ls --missing` lists the tool.
func fakeInstalledMise(t *testing.T) string {
	t.Helper()
	fake := filepath.Join(t.TempDir(), "mise")
	const script = "#!/bin/sh\n" +
		"if [ \"$1\" = ls ]; then [ -n \"$FAKE_MISSING\" ] && echo \"$FAKE_MISSING (missing)\"; exit 0; fi\n" +
		"if [ -n \"$FAKE_MISSING\" ]; then\n" +
		"  if [ \"$MISE_OFFLINE\" = 1 ] && [ \"$MISE_AUTO_INSTALL\" = 0 ] && [ \"$MISE_EXEC_AUTO_INSTALL\" = 0 ]; then echo \"mise WARN missing: $FAKE_MISSING\" >&2\n" +
		"  else echo \"mise ERROR Failed to install core:$FAKE_MISSING: failed create_dir_all: Operation not permitted (os error 1)\" >&2; exit 1; fi\n" +
		"fi\n" +
		"shift 2\nexec \"$@\"\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return fake
}

// test:draft-check-uses-installed-toolchain-read-only (D-620): mise must never
// install while the check runs (a requirement window cannot write the mise data
// directory): a tool mise cannot resolve there does not make it try an install
// and fail the probe; the check runs the commands on what is installed, as the
// pipeline's sessions do (D-381).
func TestDraftCheckUsesInstalledToolchainReadOnly(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	f.mise = fakeInstalledMise(t)
	f.acc.Exec = rehearse.DefaultAcc().Exec
	f.acc.Environ = func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=/h", "FAKE_MISSING=rust@1.100.1"} }
	code, out, _ := f.check(t, accDraft(t, "exit 0"))
	if code != 0 || strings.Contains(out, "could not run") || !strings.Contains(out, "passes on the base branch") {
		t.Fatalf("code %d, stdout %q", code, out)
	}
}

// test:draft-check-missing-toolchain-reported (D-620): a tool mise.toml pins
// that is not installed here is named in the output (one line, the tool and
// version), the commands still run, and the check does not fail on it: the
// pipeline's own check would run the same commands the same way.
func TestDraftCheckMissingToolchainReported(t *testing.T) {
	f := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	f.mise = fakeInstalledMise(t)
	f.acc.Exec = rehearse.DefaultAcc().Exec
	f.acc.Environ = func() []string { return []string{"PATH=/usr/bin:/bin", "HOME=/h", "FAKE_MISSING=rust@1.100.1"} }
	code, out, _ := f.check(t, accDraft(t, "exit 3"))
	if code != 0 {
		t.Errorf("code %d, want 0; stdout %q", code, out)
	}
	if !strings.Contains(out, "not installed") || !strings.Contains(out, "rust@1.100.1") {
		t.Errorf("the missing tool is not named: %q", out)
	}
	if !strings.Contains(out, "fails on the base branch (exit 3)") {
		t.Errorf("the command must have run: %q", out)
	}
	f2 := newAccFake(t)
	wiringHome(t, plainProjectTOML)
	f2.mise = fakeInstalledMise(t)
	f2.acc.Exec = rehearse.DefaultAcc().Exec
	_, out2, _ := f2.check(t, accDraft(t, "exit 0"))
	if strings.Contains(out2, "not installed") {
		t.Errorf("nothing is missing, nothing to report: %q", out2)
	}
}
