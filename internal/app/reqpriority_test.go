package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
)

// test:req-priority-command-changes-stored-priority (D-187): `foreman req priority`
// reaches the state engine through the socket; bad values, finished and unknown
// requirements are refused and change nothing.
func TestReqPriorityCommandChangesStoredPriority(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, _ := notifyApp(t, time.Unix(1_800_000_000, 0))
	for _, id := range []string{"R-a-1", "R-a-2"} {
		mustInsertReq(t, a.Stores.Work, submittedReq(id))
	}
	home := shortDir(t)
	mustExec(t, a.Stores.Work, `UPDATE requirements SET dropped_reason = 'test' WHERE id = 'R-a-2'`)
	err2 := os.MkdirAll(filepath.Join(home, "db"), 0o700)
	ln, err3 := server.Listen(home)
	if err := errors.Join(err2, err3); err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- server.Serve(sctx, ln, server.Source{ReqPriority: a.ReqPriority}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	for _, c := range []struct{ id, set, stored string }{
		{"R-a-1", "P0", "P0"}, {"R-a-1", "P9", "P0"}, {"R-a-2", "P1", "P2"}, {"R-a-404", "P1", ""},
	} {
		_, err := client.ReqPriority(ctx, server.SocketPath(home), c.id, c.set)
		got := strings.Join(mustColumn[string](t, a.Stores.Work, `SELECT priority FROM requirements WHERE id = ?`, c.id), "") // "" for an unknown id
		if (err == nil) != (c.set == c.stored) || got != c.stored {
			t.Errorf("%s -> %s: err %v, stored %q, want %q", c.id, c.set, err, got, c.stored)
		}
	}
}
