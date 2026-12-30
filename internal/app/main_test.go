package app

import (
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/scripted"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// TestMain lets the test binary double as the session launcher and as the
// scripted model process, as the composed daemon starts sessions by re-running
// its own executable.
func TestMain(m *testing.M) {
	launch.MaybeRunSession()
	scripted.MaybeRunChild()
	os.Exit(sqlite.WithTemplate(func() int { return launch.RunTrackingShortTmp(m.Run) })) // the Runs' short TMPDIRs live in /tmp: remove them
}
