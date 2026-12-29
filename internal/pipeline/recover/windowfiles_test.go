package recover

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// The retention sweeps that work under FOREMAN_HOME or name windows never
// delete a window's private documents, however old (D-686).
// test:cleanup-keeps-window-private-docs (D-686)
func TestCleanupKeepsWindowPrivateDocs(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	doc := filepath.Join(home, "windows", "p-req", "private", "notes.md")
	if err := os.MkdirAll(filepath.Dir(doc), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(doc, []byte("old design\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, p := range []string{doc, filepath.Dir(doc), filepath.Dir(filepath.Dir(doc))} {
		if err := os.Chtimes(p, old, old); err != nil {
			t.Fatal(err)
		}
	}
	later := old.AddDate(100, 0, 0)
	if _, err := SweepFailedRuns(home, later); err != nil {
		t.Fatal(err)
	}
	if _, err := SweepShortTmp(root, home, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := shorttmp.SweepPressure(root, later, 0, func(string) bool { return false }); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(doc); err != nil || string(b) != "old design\n" {
		t.Fatalf("private document: %q %v", b, err)
	}
}
