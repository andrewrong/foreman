package sched

import (
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// TestMain migrates the databases once: nearly every test here opens its own,
// and under -race three migrations per test were most of the package's time.
func TestMain(m *testing.M) { os.Exit(sqlite.WithTemplate(m.Run)) }
