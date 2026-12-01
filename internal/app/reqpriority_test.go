package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:req-priority-command-changes-stored-priority (D-187): `foreman req
// priority` goes through the command socket to the daemon's handler and the
// state engine; the requirement row holds the new priority afterwards, a value
// outside P0..P3 and a finished requirement are refused and change nothing.
func TestReqPriorityCommandChangesStoredPriority(t *testing.T) {
	ctx := context.Background()
	a, _ := notifyApp(t, time.Unix(1_800_000_000, 0))
	for _, id := range []string{"R-a-1", "R-a-2"} {
		r := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
			SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
				Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
		if err := state.InsertRequirement(ctx, a.Stores.Work, r); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := a.Engine.TransitionReq(ctx, a.Stores.Work, "R-a-2", state.Event{Name: "owner_drop", DropReason: "test"}); err != nil {
		t.Fatal(err)
	}
	home := shortDir(t)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	sctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(sctx, ln, server.Source{ReqPriority: a.ReqPriority}.Handler())
	}()
	t.Cleanup(func() { cancel(); <-done })
	sock := server.SocketPath(home)

	prio := func(id string) (p string) {
		err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT priority FROM requirements WHERE id = ?`, id).Scan(&p)
		})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if _, err := client.ReqPriority(ctx, sock, "R-a-1", "P0"); err != nil || prio("R-a-1") != "P0" {
		t.Fatalf("set P0: %v, stored %s", err, prio("R-a-1"))
	}
	if _, err := client.ReqPriority(ctx, sock, "R-a-1", "P9"); err == nil || prio("R-a-1") != "P0" {
		t.Errorf("P9 must be refused and change nothing: %v, stored %s", err, prio("R-a-1"))
	}
	if _, err := client.ReqPriority(ctx, sock, "R-a-2", "P1"); err == nil || prio("R-a-2") != "P2" {
		t.Errorf("a dropped requirement must be refused: %v, stored %s", err, prio("R-a-2"))
	}
	if _, err := client.ReqPriority(ctx, sock, "R-a-404", "P1"); err == nil {
		t.Error("an unknown requirement must be refused")
	}
}
