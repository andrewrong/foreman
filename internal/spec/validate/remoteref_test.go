package validate

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:draft-rejects-origin-remote-ref (D-489): a command item that hands git a
// revision starting with origin/ can never pass, because the pipeline's session
// clones have no origin/* remote-tracking refs (git exits 128).
func TestDraftRejectsOriginRemoteRef(t *testing.T) {
	for _, cmd := range []string{
		"git diff --quiet origin/main -- compose.yaml Dockerfile",
		"git diff origin/HEAD",
		"git log --oneline origin/main...HEAD",
		"git diff HEAD..origin/main --stat",
		"cd app && git rev-parse --verify origin/main",
		"git diff --quiet '^origin/main' HEAD",
	} {
		d := draftWith(model.Acceptance{Verify: model.VerifyCommand, VerifyDetail: cmd, SandboxOK: true})
		p := problemsOf(d, LocalEnv{})
		for _, w := range []string{"E-ACC.remote_ref", "A1", "origin/", "`main`"} {
			if !strings.Contains(p, w) {
				t.Errorf("%q: problems lack %q:\n%s", cmd, w, p)
			}
		}
	}
}

// test:draft-accepts-commands-without-origin-ref (D-489): a command that only
// mentions origin/ without handing it to git as a revision is not rejected, and
// neither is a local branch name.
func TestDraftAcceptsCommandsWithoutOriginRef(t *testing.T) {
	for _, cmd := range []string{
		"git diff --quiet main -- compose.yaml Dockerfile",
		"grep -rn origin/main docs",
		"git diff main -- docs/origin/x",
		"git diff main -- origin/x",
		"git log --grep=origin/main main",
		"echo origin/main && git status",
		"test -f docs/origin/readme.md",
	} {
		d := draftWith(model.Acceptance{Verify: model.VerifyCommand, VerifyDetail: cmd, SandboxOK: true})
		if p := problemsOf(d, LocalEnv{}); p != "" {
			t.Errorf("%q must be accepted: %s", cmd, p)
		}
	}
}
