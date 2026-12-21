package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:e2e-binary-tracks-short-tmp (D-569): a short TMPDIR that a scenario's
// Run creates is recorded by the test binary's TestMain, which removes it when
// the binary ends; before, every e2e run left its fm-<run>-<tag> directories
// in the tmp root.
func TestE2eBinaryTracksShortTmp(t *testing.T) {
	logFile := os.Getenv("FOREMAN_SHORT_TMP_LOG")
	if logFile == "" {
		t.Fatal("the e2e TestMain does not track the short TMPDIRs it creates")
	}
	home := testkit.ShortDir(t, "fmtr")
	dir, err := launch.EnsureShortTmp("r1", filepath.Join(home, "runs", "r1"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	b, err := os.ReadFile(logFile)
	if err != nil || !strings.Contains(string(b), dir) {
		t.Errorf("tracking log %s (err %v) does not list %s", logFile, err, dir)
	}
}
