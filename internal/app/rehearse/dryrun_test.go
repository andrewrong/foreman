package rehearse

import (
	"context"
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
