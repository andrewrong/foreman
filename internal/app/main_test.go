package app

import (
	"context"
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// TestMain lets the test binary double as the session launcher and as the
// scripted model process, as the composed daemon starts sessions by re-running
// its own executable.
func TestMain(m *testing.M) {
	launch.MaybeRunSession()
	// It inherits the scripted child's environment, so this comes first: a hook
	// that replayed the script would recurse.
	if len(os.Args) > 1 && os.Args[1] == leaks.HookFlag {
		// A session's git hook (D-704): run only where a test asks for it.
		if os.Getenv("FOREMAN_TEST_HOOK") == "1" {
			os.Exit(leaks.RunHook(context.Background(), os.Args[2:], os.Stderr))
		}
		os.Exit(0)
	}
	scripted.MaybeRunChild()
	os.Exit(sqlite.WithTemplate(func() int { return launch.RunTrackingShortTmp(m.Run) })) // the Runs' short TMPDIRs live in /tmp: remove them
}
