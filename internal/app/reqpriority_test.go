package app

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// test:req-priority-command-changes-stored-priority (D-187): `foreman req priority`
// reaches the state engine through the socket; bad values, finished and unknown
// requirements are refused and change nothing.
func TestReqPriorityCommandChangesStoredPriority(t *testing.T) {
	ctx := context.Background()
	a, _ := notifyApp(t, time.Unix(1_800_000_000, 0))
	for _, id := range []string{"R-a-1", "R-a-2"} {
		if err := state.InsertRequirement(ctx, a.Stores.Work, submittedReq(id)); err != nil {
			t.Fatal(err)
		}
	}
	home := shortDir(t)
	err1 := a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE requirements SET dropped_reason = 'test' WHERE id = 'R-a-2'`)
		return err
	})
	err2 := os.MkdirAll(filepath.Join(home, "db"), 0o700)
	ln, err3 := server.Listen(home)
	if err := errors.Join(err1, err2, err3); err != nil {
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
		var got string
		_ = a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT priority FROM requirements WHERE id = ?`, c.id).Scan(&got)
		})
		if (err == nil) != (c.set == c.stored) || got != c.stored {
			t.Errorf("%s -> %s: err %v, stored %q, want %q", c.id, c.set, err, got, c.stored)
		}
	}
}
