package privreview

import (
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// every database of this package starts from one migrated copy
func TestMain(m *testing.M) { os.Exit(sqlite.WithTemplate(m.Run)) }
