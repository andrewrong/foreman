package devcmd_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/devcmd"
	"github.com/andrewrong/foreman/internal/testkit"
)

// The window command reads main's open notes from the daemon socket; a daemon
// that is not running is an error the window reports, not a crash (D-378).
// test:window-notes-from-daemon (D-378)
func TestWindowNotesFromDaemon(t *testing.T) {
	home := clitest.ShortHome(t)
	testkit.Mkdir(t, filepath.Join(home, "db"))
	if _, err := devcmd.DaemonNotes(home); err == nil {
		t.Error("no daemon: expected an error")
	}
	src := server.Source{Notes: &server.NoteHooks{
		List: func(context.Context) (string, error) { return "#4  来自 optdesk\n    restart hangs", nil },
	}}
	clitest.ServeSource(t, home, src)
	got, err := devcmd.DaemonNotes(home)
	if err != nil || !strings.Contains(got, "#4") || !strings.Contains(got, "restart hangs") {
		t.Errorf("notes = %q, %v", got, err)
	}
}
