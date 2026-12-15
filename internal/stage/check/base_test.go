package check

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// wideOverride is a project-wide L0 command list as schema.ProfileOverrides
// builds it from [[ci]] l0 (D-167).
func wideOverride(cmds ...[]string) map[string]model.ProfileOverride {
	return map[string]model.ProfileOverride{model.ProjectWide: {L0: &cmds}}
}

func runWide(t *testing.T, w *world, ov map[string]model.ProfileOverride, change map[string]string) (model.Event, string) {
	t.Helper()
	w.writeFiles(change)
	r := w.req()
	r.Commands, r.Profiles, r.Override = nil, testProfiles(), ov
	ev, err := Run(context.Background(), w.env, r)
	if err != nil {
		t.Fatal(err)
	}
	b := testkit.ReadFile(t, filepath.Join(r.RunDir, L0LogFile))
	return ev, b
}

// The project's own L0 command runs on a step that touches no language root,
// gets the default-branch commit as {base_sha} and FOREMAN_BASE_SHA, and that
// commit is the one the step branched from (the pull request base of CI).
func TestL0BaseShaReachesProjectCommands(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	base, err := w.git.Run(context.Background(), w.sess.Dir, "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	base = strings.TrimSpace(base)
	// The log redacts long hex, so the command itself compares the values.
	say := []string{"sh", "-c", `[ "$1" = "$FOREMAN_BASE_SHA" ] && [ "$1" = "` + base + `" ] && echo base-matches`, "sh", BasePlaceholder}
	ev, log := runWide(t, w, wideOverride(say), map[string]string{"README.md": "docs only\n"})
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	mustHave(t, log, "# l0 go .: untouched", "base-matches")
}

// A failing project-wide command fails the check like a language command does,
// and an L0 without any project-wide command is unchanged.
func TestL0ProjectCommandFailureFailsCheck(t *testing.T) {
	t.Parallel()
	w := newWorldSeeded(t, nil, seedMultiLang())
	ev, log := runWide(t, w, wideOverride([]string{"sh", "-c", "echo ratchet grew; exit 1"}), map[string]string{"README.md": "x\n"})
	if ev.Name != model.EventCheckFail || !strings.Contains(ev.LogTail, "ratchet grew") {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	w2 := newWorldSeeded(t, nil, seedMultiLang())
	ev, log = runWide(t, w2, nil, map[string]string{"README.md": "x\n"})
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
}
