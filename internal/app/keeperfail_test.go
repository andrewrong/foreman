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
)

func addWindow(t *testing.T, home, id, project string) string {
	t.Helper()
	dir := filepath.Join(home, "windows", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	toml := "kind = \"req\"\ncwd = \"" + t.TempDir() + "\"\nproject = \"" + project + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte(toml), 0o600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(dir, "mailbox")
}

func notesIn(t *testing.T, mailbox string) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(mailbox, "*.note"))
	var out []string
	for _, f := range files {
		b, _ := os.ReadFile(f)
		out = append(out, string(b))
	}
	return out
}

func mainNotes(t *testing.T, a *App) []string {
	t.Helper()
	var out []string
	err := a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rs, err := tx.Query(`SELECT text FROM main_notes ORDER BY id`)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var s string
			if err := rs.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rs.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// test:keeper-deploy-failed-reaches-windows (D-415): a failure the keeper
// reports over its socket is left, with the reason and the exact command, as a
// note in the main window and in the window of the project that owns the repo
// (not in another project's); the same failure is not left twice, also when the
// daemon was restarted (the dedupe is in the global database); a new failure of
// the service is.
func TestKeeperDeployFailedReachesWindows(t *testing.T) {
	r := newHealthRig(t)
	home := shortDir(t)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	serve := func(a *App) {
		go func() {
			done <- server.Serve(ctx, ln, server.Source{Keeper: a.keeperHooks(nil, home, r.clk)}.Handler())
		}()
	}
	serve(r.app)
	t.Cleanup(func() { cancel(); <-done })
	r.app.live = &liveRun{Repos: map[string]string{"acme/demo": "demo"}}
	mine := addWindow(t, home, "demo-req", "demo")
	other := addWindow(t, home, "other-req", "someone-else")
	sock := server.SocketPath(home)
	f := server.KeeperDeployFailed{Service: "optdesk-serve", Repo: "acme/demo", Command: "foreman deploy optdesk-serve", Attempts: 3,
		Reason: "foreman source fetch: git fetch: exit 128: Could not resolve host: github.com", Since: time.Date(2026, 12, 13, 2, 0, 59, 0, time.UTC)}
	for range 2 {
		if err := client.KeeperDeployFailed(context.Background(), sock, f); err != nil {
			t.Fatal(err)
		}
	}
	for name, got := range map[string][]string{"project window": notesIn(t, mine), "main window": mainNotes(t, r.app)} {
		if len(got) != 1 || !strings.Contains(got[0], "Could not resolve host") || !strings.Contains(got[0], "foreman deploy optdesk-serve") || !strings.Contains(got[0], "optdesk-serve") {
			t.Errorf("%s: %q", name, got)
		}
	}
	if got := notesIn(t, other); len(got) != 0 {
		t.Errorf("another project's window was told: %q", got)
	}

	f.Since = f.Since.Add(26 * time.Hour) // a later failure of the same service is news again
	if err := client.KeeperDeployFailed(context.Background(), sock, f); err != nil {
		t.Fatal(err)
	}
	if len(notesIn(t, mine)) != 2 || len(mainNotes(t, r.app)) != 2 {
		t.Errorf("a new failure was not told: %d project, %d main notes", len(notesIn(t, mine)), len(mainNotes(t, r.app)))
	}

	// a repo that is no project's: the main window only
	f.Repo, f.Service = "acme/stray", "stray"
	if err := client.KeeperDeployFailed(context.Background(), sock, f); err != nil {
		t.Fatal(err)
	}
	if len(mainNotes(t, r.app)) != 3 || len(notesIn(t, mine)) != 2 {
		t.Errorf("stray repo: %d main notes, %d project notes", len(mainNotes(t, r.app)), len(notesIn(t, mine)))
	}
}

// test:keeper-deploy-failed-dedupe-survives-restart (D-415): a daemon that
// restarted (no memory of what it told) does not tell the same failure again.
func TestKeeperDeployFailedDedupeSurvivesRestart(t *testing.T) {
	r := newHealthRig(t)
	home := shortDir(t)
	r.app.live = &liveRun{Repos: map[string]string{"acme/demo": "demo"}}
	mine := addWindow(t, home, "demo-req", "demo")
	f := server.KeeperDeployFailed{Service: "optdesk-serve", Repo: "acme/demo", Command: "foreman deploy optdesk-serve", Reason: "x", Since: time.Unix(1_800_000_000, 0)}
	for range 2 { // each keeperHooks is a daemon start: nothing is remembered but the database
		if err := r.app.keeperHooks(nil, home, r.clk).DeployFailed(context.Background(), f); err != nil {
			t.Fatal(err)
		}
	}
	if len(notesIn(t, mine)) != 1 || len(mainNotes(t, r.app)) != 1 {
		t.Fatalf("%d project notes, %d main notes after a restart", len(notesIn(t, mine)), len(mainNotes(t, r.app)))
	}
}
