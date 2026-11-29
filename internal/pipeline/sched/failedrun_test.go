package sched

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
)

func writeRunFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func namesIn(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// D-108: a Run whose outcome is not ok leaves its evidence files (and no cache
// or checkout trees) in runs-failed/<run id>/; a successful Run leaves
// nothing; entries older than seven days are swept.
func TestFailedRunKept(t *testing.T) {
	home := t.TempDir()
	clk := clock.NewFake(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))
	s := &Scheduler{d: Deps{Home: home, TmpRoot: t.TempDir(), Clock: clk}}
	runs := filepath.Join(home, "runs")
	evidence := []string{"stdout.log", "stderr.log", "result.json", "context.md", "prompt.md", "l0.log", "srt-settings.json"}
	for _, id := range []string{"bad", "good"} {
		for _, f := range evidence {
			writeRunFile(t, filepath.Join(runs, id, f), id+" "+f)
		}
		for _, tree := range []string{"gocache/aa/obj", "gomodcache/m/x.go", "home/.config/x", "wt/main.go", "l0/main.go"} {
			writeRunFile(t, filepath.Join(runs, id, tree), "tree")
		}
	}

	if err := s.removeRunFiles("bad", "infra"); err != nil {
		t.Fatal(err)
	}
	if err := s.removeRunFiles("good", "ok"); err != nil {
		t.Fatal(err)
	}
	if got := namesIn(t, runs); len(got) != 0 {
		t.Fatalf("run directories left behind: %v", got)
	}
	failed := recover.FailedRunsDir(home)
	if got := namesIn(t, failed); len(got) != 1 || got[0] != "bad" {
		t.Fatalf("runs-failed holds %v, want only the failed run", got)
	}
	kept := namesIn(t, filepath.Join(failed, "bad"))
	if len(kept) != len(evidence) {
		t.Fatalf("kept %v, want exactly the evidence files %v (no cache or checkout trees)", kept, evidence)
	}
	body, err := os.ReadFile(filepath.Join(failed, "bad", "result.json"))
	if err != nil || string(body) != "bad result.json" {
		t.Fatalf("kept result.json = %q, %v", body, err)
	}

	// Six days on the entry is still there; eight days on it is swept.
	clk.Advance(6 * 24 * time.Hour)
	if n, err := recover.SweepFailedRuns(home, clk.Now()); err != nil || n != 0 {
		t.Fatalf("sweep after 6 days removed %d, %v", n, err)
	}
	clk.Advance(2 * 24 * time.Hour)
	if n, err := recover.SweepFailedRuns(home, clk.Now()); err != nil || n != 1 {
		t.Fatalf("sweep after 8 days removed %d, %v", n, err)
	}
	if got := namesIn(t, failed); len(got) != 0 {
		t.Fatalf("expired entry left: %v", got)
	}
}
