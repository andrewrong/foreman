package stages

import (
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// TestMain lets the test binary double as the session launcher: the stage
// starts a session by re-running its own executable.
func TestMain(m *testing.M) {
	launch.MaybeRunSession()
	os.Exit(launch.RunTrackingShortTmp(m.Run))
}
