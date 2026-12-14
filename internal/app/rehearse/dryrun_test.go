package rehearse

import (
	"context"
	"os"
	"strings"
	"testing"
)

func TestRehearsalDryRunSyntheticAcceptance(t *testing.T) {
	repo := gitRepo(t, map[string]string{"ok.txt": "fine\n"})
	dir := t.TempDir()
	if err := Checkout(context.Background(), repo, "main", dir); err != nil {
		t.Fatal(err)
	}
	// The L0 commands and the [[ci]] l0 rows run in the clean checkout; a
	// failing baseline is a failed rehearsal (unlike the draft check).
	st := DryRun(context.Background(), dir, []string{"test -f ok.txt", "test -f missing.txt"}, os.Environ())
	if st.OK || st.Stage != StageDryRun || !strings.Contains(st.Detail, "missing.txt") {
		t.Fatalf("failing command must fail the stage and name it: %+v", st)
	}
	if st := DryRun(context.Background(), dir, []string{"test -f ok.txt"}, os.Environ()); !st.OK {
		t.Fatalf("passing commands: %+v", st)
	}
	if st := DryRun(context.Background(), dir, nil, os.Environ()); st.OK {
		t.Fatalf("no L0 command at all is not a rehearsal: %+v", st)
	}
	if _, err := os.Stat(dir + "/missing.txt"); err == nil {
		t.Fatal("unexpected file")
	}
}
