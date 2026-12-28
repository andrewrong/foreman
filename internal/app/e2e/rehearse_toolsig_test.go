package e2e

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// TestStartupRewarmsCacheWithoutToolRecord (D-553): the project cache was
// warmed at the current head by a foreman older than D-549, so it has no
// tool-sig record; the next warm-up pass (here the one of the onboarding
// rehearsal, the same warmIfAdvanced the daemon runs on start) extends that
// version in place and writes the record, and the pass after it is a no-op.
func TestStartupRewarmsCacheWithoutToolRecord(t *testing.T) {
	t.Parallel()
	f, a, _, _ := kit.WorldTuned(t, &kit.ScriptQueue{}, func(*app.Config) {})
	f.PushMain(map[string]string{"p.go": "package p\n"}, "move the head")
	head := f.RemoteSHA("refs/heads/" + f.TargetName())
	cache := filepath.Join(f.Home, "cache", "p")
	if _, err := a.OnboardRehearse(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	live, err := launch.LiveVersion(cache)
	if err != nil {
		t.Fatal(err)
	}
	sig := filepath.Join(cache, live, "tool-sig")
	if err := os.Remove(sig); err != nil { // the cache as a foreman older than D-549 left it
		t.Fatal(err)
	}
	if launch.WarmCurrent(cache, head) {
		t.Fatal("a cache without a tool-sig record must not be current")
	}
	if _, err := a.OnboardRehearse(context.Background(), "p"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sig); err != nil {
		t.Errorf("the warm-up pass wrote no tool-sig record: %v", err)
	}
	if !launch.WarmCurrent(cache, head) {
		t.Errorf("the cache is not current after the pass (warmed %q)", launch.WarmedCommit(cache))
	}
	if again, _ := launch.LiveVersion(cache); again != live {
		t.Errorf("live version %s -> %s: the record must be added in place", live, again)
	}
}
