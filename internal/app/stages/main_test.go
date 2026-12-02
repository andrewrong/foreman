package stages

import (
	"context"
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// TestMain lets the test binary double as the session launcher: the stage
// starts a session by re-running its own executable.
func TestMain(m *testing.M) {
	launch.MaybeRunSession()
	if os.Getenv("FOREMAN_TEST_AS_L0") != "" { // the script's "foreman l0 run" callback
		os.Exit(stagecheck.RunL0Script(context.Background(), os.Args[len(os.Args)-1], os.Stdout))
	}
	os.Exit(launch.RunTrackingShortTmp(m.Run))
}
