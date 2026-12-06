package app

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// liveRig is an App with a work.db, the live tracker over it and a fake clock.
type liveRig struct {
	t    *testing.T
	ctx  context.Context
	clk  *clock.Fake
	st   *sqlite.Stores
	app  *App
	sent []string
}

func newLiveRig(t *testing.T) *liveRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	r := &liveRig{t: t, ctx: context.Background(), clk: clk, st: st}
	r.app = &App{Stores: st, live: &liveRun{
		Tracker: &livetrack.Tracker{DB: st.Work, Clock: clk},
		Repos:   map[string]string{"acme/demo": "demo"},
		Alarm:   30 * time.Minute, Stuck: 24 * time.Hour,
	}}
	return r
}

// merged inserts a requirement and the row bpexec writes at its merge.
func (r *liveRig) merged(id, title, sha string) {
	r.t.Helper()
	err := r.st.Work.Write(r.ctx, func(tx *sql.Tx) error {
		if _, err := tx.Exec(`INSERT INTO requirements (id, kind, source, priority, spec_version, spec, branch, size)
			VALUES (?, 'feature', 'owner', 'P2', 1, json_object('title', ?), 'foreman/x', 's')`, id, title); err != nil {
			return err
		}
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES (?, 'demo', ?, ?, '["src/a.go"]')`,
			id, r.clk.Now().UTC().Format("2006-01-02T15:04:05.000000000Z07:00"), sha)
		return err
	})
	if err != nil {
		r.t.Fatal(err)
	}
}

func (r *liveRig) state(id string) string {
	r.t.Helper()
	var s string
	err := r.st.Work.Read(r.ctx, func(tx *sql.Tx) error {
		return tx.QueryRow(`SELECT state FROM req_live WHERE req_id = ?`, id).Scan(&s)
	})
	if err != nil {
		r.t.Fatal(err)
	}
	return s
}

// TestKeeperLiveReachesRequirements: a good deploy reported by the keeper over
// the socket marks the merged requirements the deployed commit contains live in
// work.db and answers their titles, which the keeper puts in its one notice
// (D-331).
func TestKeeperLiveReachesRequirements(t *testing.T) {
	r := newLiveRig(t)
	r.merged("R-demo-1", "add the export button", "sha-1")
	r.merged("R-demo-2", "fix the login redirect", "sha-2")
	r.merged("R-demo-3", "not deployed yet", "sha-9")
	d, err := os.MkdirTemp("/tmp", "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	if err := os.MkdirAll(filepath.Join(d, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(d)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = server.Serve(ctx, ln, server.Source{Keeper: r.app.keeperHooks(nil, d)}.Handler())
	}()
	t.Cleanup(func() { cancel(); <-done })

	titles, err := client.KeeperLive(r.ctx, server.SocketPath(d), "acme/demo", "deployed-sha", []string{"deployed-sha", "sha-2", "sha-1"})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(titles, "|"); got != "add the export button|fix the login redirect" {
		t.Fatalf("titles %q", got)
	}
	if r.state("R-demo-1") != "live" || r.state("R-demo-2") != "live" || r.state("R-demo-3") != "pending" {
		t.Fatalf("states %s %s %s", r.state("R-demo-1"), r.state("R-demo-2"), r.state("R-demo-3"))
	}
	if _, err := client.KeeperLive(r.ctx, server.SocketPath(d), "other/repo", "x", nil); err != nil {
		t.Fatalf("a repo that is not a project is not an error: %v", err)
	}
}
