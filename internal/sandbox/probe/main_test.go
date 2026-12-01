package probe

import (
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

func TestMain(m *testing.M) {
	launch.MaybeRunSession() // the test binary serves GOCACHEPROG inside the sandbox
	os.Exit(m.Run())
}
