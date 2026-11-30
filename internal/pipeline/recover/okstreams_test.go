package recover

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// The streams of the last 20 Runs that ended well are kept for calibrating the
// silence thresholds; older ones go, and so does everything else of the Run.
func TestOkRunStreamsKeptLast20(t *testing.T) {
	home := shortHome(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	const keep = 20
	for i := 1; i <= 25; i++ {
		id := fmt.Sprintf("r%d", i)
		mkfile(t, filepath.Join(RunsDir(home), id, "result.json"))
		if err := os.WriteFile(filepath.Join(RunsDir(home), id, "stdout.log"), []byte("stream of "+id+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := KeepOKStream(home, id, clk.Now(), keep); err != nil {
			t.Fatal(err)
		}
		if err := RemoveRunDir(home, id); err != nil {
			t.Fatal(err)
		}
		if i%5 != 0 { // some Runs end within the same second, the order must still hold
			clk.Advance(time.Minute)
		}
	}
	entries, err := os.ReadDir(OKStreamsDir(home))
	if err != nil || len(entries) != keep {
		t.Fatalf("runs-ok holds %d entries (err %v), want %d", len(entries), err, keep)
	}
	for i := 1; i <= 25; i++ {
		id := fmt.Sprintf("r%d", i)
		raw, err := os.ReadFile(filepath.Join(OKStreamsDir(home), id, "stdout.log"))
		switch {
		case i <= 5 && err == nil:
			t.Errorf("%s is older than the newest %d and must be gone", id, keep)
		case i > 5 && (err != nil || string(raw) != "stream of "+id+"\n"):
			t.Errorf("%s: stream %q err %v, want its own stdout.log", id, raw, err)
		}
	}
	if entries, _ := os.ReadDir(RunsDir(home)); len(entries) != 0 {
		t.Errorf("runs/ still holds %d entries; the kept streams must live outside it (D-086)", len(entries))
	}
}

func TestOKRunStreamNeedsAStreamAndAPositiveKeep(t *testing.T) {
	home := shortHome(t)
	now := time.Unix(1_800_000_000, 0)
	mkfile(t, filepath.Join(RunsDir(home), "r1", "result.json")) // an L0 Run: no stdout.log
	mkfile(t, filepath.Join(RunsDir(home), "r2", "stdout.log"))
	for _, c := range []struct {
		id   string
		keep int
	}{{"r1", 20}, {"r2", 0}} {
		if err := KeepOKStream(home, c.id, now, c.keep); err != nil {
			t.Fatal(err)
		}
	}
	if exists(OKStreamsDir(home)) {
		t.Error("runs-ok was created for a Run without a stream, or with keep 0")
	}
	if err := KeepOKStream(home, "../x", now, 20); err == nil {
		t.Error("a run id with a path separator was accepted")
	}
}
