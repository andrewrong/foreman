package recover

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// test:ok-run-keeps-context (D-162): a Run that ended well leaves its
// context.md (the exact text the session was given, review packet included)
// next to its stream in runs-ok/, so cost can be read against what the
// reviewer was shown; a Run without one keeps only the stream.
func TestOkRunKeepsContext(t *testing.T) {
	home := shortHome(t)
	now := time.Unix(1_800_000_000, 0)
	for id, ctx := range map[string]string{"r1": "# Context\n\n## Diff since last review\n", "r2": ""} {
		if err := os.MkdirAll(filepath.Join(RunsDir(home), id), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(RunsDir(home), id, "stdout.log"), []byte("s\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if ctx != "" {
			if err := os.WriteFile(filepath.Join(RunsDir(home), id, "context.md"), []byte(ctx), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if err := KeepOKStream(home, id, now, 20); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(OKStreamsDir(home), "r1", "context.md"))
	if err != nil || string(raw) != "# Context\n\n## Diff since last review\n" {
		t.Errorf("r1 context.md = %q, %v", raw, err)
	}
	if _, err := os.Stat(filepath.Join(OKStreamsDir(home), "r2", "stdout.log")); err != nil {
		t.Errorf("r2 keeps its stream: %v", err)
	}
	if _, err := os.Stat(filepath.Join(OKStreamsDir(home), "r2", "context.md")); err == nil {
		t.Error("r2 had no context.md to keep")
	}
}
