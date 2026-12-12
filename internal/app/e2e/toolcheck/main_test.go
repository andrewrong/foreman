package toolcheck

import (
	"testing"

	"github.com/andrewrong/foreman/internal/app/e2e/kit"
)

// TestMain makes the test binary double as the session launcher and the
// scripted model process, and builds the shared warm-cache seed.
func TestMain(m *testing.M) { kit.Main(m) }
