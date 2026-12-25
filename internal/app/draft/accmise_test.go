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
