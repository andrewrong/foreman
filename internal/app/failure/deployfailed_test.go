package failure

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
	"github.com/andrewrong/foreman/internal/notify/note"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// deployRig is the daemon side of the keeper's DeployFailed call: the real
// stores in dir and a home whose windows are real files. start is a daemon
// start: nothing is remembered across two of them but the database.
type deployRig struct {
	st   *sqlite.Stores
	clk  *clock.Fake
	home string
}

func newDeployRig(t *testing.T) *deployRig {
	t.Helper()
	clk := clock.NewFake(time.Date(2026, 12, 13, 2, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	home, err := os.MkdirTemp(testkit.ShortRoot(), "fml") // unix socket paths are short on macOS
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &deployRig{st: st, clk: clk, home: home}
}

func (r *deployRig) start() *server.KeeperHooks {
	d := DeployFailed{Global: r.st.Global, Home: r.home,
		Main: func(ctx context.Context, text string) error {
			_, err := note.Store{DB: r.st.Work, Clock: r.clk}.Add(ctx, "foreman", text)
			return err
		},
		Project: func(repo string) (string, bool) { p, ok := map[string]string{"acme/demo": "demo"}[repo]; return p, ok }}
	return &server.KeeperHooks{DeployFailed: d.Tell}
}

func (r *deployRig) mainNotes(t *testing.T) []string {
	t.Helper()
	var out []string
	err := r.st.Work.Read(context.Background(), func(tx *sql.Tx) error {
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

// test:keeper-deploy-failed-reaches-windows (D-415): a failure the keeper
// reports over its socket is left, with the reason and the exact command, as a
// note in the main window and in the window of the project that owns the repo
// (not in another project's); the same failure is not left twice, also when the
// daemon was restarted (the dedupe is in the global database); a new failure of
// the service is.
func TestKeeperDeployFailedReachesWindows(t *testing.T) {
	r := newDeployRig(t)
	home := r.home
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln, server.Source{Keeper: r.start()}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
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
	for name, got := range map[string][]string{"project window": notesIn(t, mine), "main window": r.mainNotes(t)} {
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
	if len(notesIn(t, mine)) != 2 || len(r.mainNotes(t)) != 2 {
		t.Errorf("a new failure was not told: %d project, %d main notes", len(notesIn(t, mine)), len(r.mainNotes(t)))
	}

	// a repo that is no project's: the main window only
	f.Repo, f.Service = "acme/stray", "stray"
	if err := client.KeeperDeployFailed(context.Background(), sock, f); err != nil {
		t.Fatal(err)
	}
	if len(r.mainNotes(t)) != 3 || len(notesIn(t, mine)) != 2 {
		t.Errorf("stray repo: %d main notes, %d project notes", len(r.mainNotes(t)), len(notesIn(t, mine)))
	}
}

// test:keeper-deploy-failed-dedupe-survives-restart (D-415): a daemon that
// restarted (no memory of what it told) does not tell the same failure again.
func TestKeeperDeployFailedDedupeSurvivesRestart(t *testing.T) {
	r := newDeployRig(t)
	home := r.home
	mine := addWindow(t, home, "demo-req", "demo")
	f := server.KeeperDeployFailed{Service: "optdesk-serve", Repo: "acme/demo", Command: "foreman deploy optdesk-serve", Reason: "x", Since: time.Unix(1_800_000_000, 0)}
	for range 2 { // each start is a daemon start: nothing is remembered but the database
		if err := r.start().DeployFailed(context.Background(), f); err != nil {
			t.Fatal(err)
		}
	}
	if len(notesIn(t, mine)) != 1 || len(r.mainNotes(t)) != 1 {
		t.Fatalf("%d project notes, %d main notes after a restart", len(notesIn(t, mine)), len(r.mainNotes(t)))
	}
}
