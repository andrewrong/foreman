package rehearse

import (
	"context"
	"github.com/andrewrong/foreman/internal/config/schema"
	"os"
	"strings"
	"testing"
)

func TestRehearsalDryRunSyntheticAcceptance(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	dir := checkoutOf(t, repo)
	// The L0 commands and the [[ci]] l0 rows run in the clean checkout; a
	// failing baseline is a failed rehearsal (unlike the draft check).
	st := DryRun(context.Background(), Acc{}, dir, []string{"test -f ok.txt", "test -f missing.txt"})
	if st.OK || st.Stage != StageDryRun || !strings.Contains(st.Detail, "missing.txt") {
		t.Fatalf("failing command must fail the stage and name it: %+v", st)
	}
	if st := DryRun(context.Background(), Acc{}, dir, []string{"test -f ok.txt"}); !st.OK {
		t.Fatalf("passing commands: %+v", st)
	}
	if st := DryRun(context.Background(), Acc{}, dir, nil); st.OK {
		t.Fatalf("no L0 command at all is not a rehearsal: %+v", st)
	}
	if _, err := os.Stat(dir + "/missing.txt"); err == nil {
		t.Fatal("unexpected file")
	}
}

// checkoutOf makes a clean checkout of repo's main through the shared Acc.
func checkoutOf(t *testing.T, repo string) string {
	t.Helper()
	dir, cleanup, err := GitCheckout(context.Background(), []string{repo}, "main")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	return dir
}

// test:rehearsal-runs-shell-l0-verbatim (D-463): the rehearsal runs the L0
// argv exactly as the L0 runner does (argv direct, no shell re-parsing), so a
// `sh -c` row with a quoted $(...) passes when it passes for the runner.
func TestRehearsalRunsShellL0Verbatim(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	dir := checkoutOf(t, repo)
	ci := []schema.CICheck{{Name: "x", L0: []string{"sh", "-c", `test -n "$(echo a b)"`}}}
	argv := [][]string{
		{"sh", "-c", `test -z "$(printf '')"`},
		{"sh", "-c", "test -f 'ok.txt' && echo \"it's\" >/dev/null"},
	}
	lines := L0Lines(argv, ci)
	if st := DryRun(context.Background(), Acc{}, dir, lines); !st.OK {
		t.Fatalf("shell L0 rows must pass the way the runner runs them: %+v", st)
	}
	bad := L0Lines([][]string{{"sh", "-c", `test -n "$(printf '')"`}}, nil)
	if st := DryRun(context.Background(), Acc{}, dir, bad); st.OK {
		t.Fatal("a genuinely failing row must still fail")
	}
	// Placeholders are filled as before.
	got := L0Lines([][]string{{"go", "vet", "{affected_go_packages}"}}, []schema.CICheck{{L0: []string{"git", "diff", "{base_sha}"}}})
	if len(got) != 2 || got[0] != "go vet ./..." || got[1] != "git diff HEAD" {
		t.Fatalf("placeholders: %q", got)
	}
}
