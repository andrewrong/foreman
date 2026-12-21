package e2e

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-565: the daemon's tick brings the owner's project directory up to date at
// start, when a requirement merged and every half hour, and `foreman status`
// shows the directory it had to leave alone.
// test:daemon-updates-project-checkouts (D-565)
func TestDaemonUpdatesProjectCheckouts(t *testing.T) {
	t.Parallel()
	cfg, clk := PipelineConfig(t, NewScriptQueue(t), nil)
	a, err := app.Compose(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	InsertBlueprintReq(t, a)

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	origin, pusher, owner := filepath.Join(root, "origin.git"), filepath.Join(root, "pusher"), filepath.Join(root, "owner")
	testkit.Git(t, root, "init", "-q", "--bare", "-b", "main", origin)
	testkit.Git(t, root, "clone", "-q", origin, pusher)
	n := 0
	push := func() string {
		n++
		testkit.WriteFile(t, filepath.Join(pusher, "f"+string(rune('0'+n))+".txt"), "x\n")
		testkit.Git(t, pusher, "add", "-A")
		testkit.Git(t, pusher, "commit", "-q", "-m", "change")
		testkit.Git(t, pusher, "push", "-q", "origin", "HEAD:main")
		return testkit.Git(t, pusher, "rev-parse", "HEAD")
	}
	push()
	testkit.Git(t, root, "clone", "-q", origin, owner)
	testkit.WriteFile(t, filepath.Join(cfg.Home, "windows", "alpha-req", "window.toml"),
		"kind = \"req\"\nproject = \"alpha\"\ncwd = \""+owner+"\"\n")
	head := func() string { return testkit.Git(t, owner, "rev-parse", "HEAD") }
	tick := func() { a.TickCheckouts(context.Background(), cfg) }

	want := push() // daemon start
	tick()
	if got := head(); got != want {
		t.Fatalf("at start: HEAD %s, want %s", got, want)
	}
	pending := push() // nothing merged, no half hour passed
	clk.Advance(time.Minute)
	tick()
	if got := head(); got == pending {
		t.Error("looked again without a merge or the interval")
	}
	if err := a.Stores.Work.Write(context.Background(), func(tx *sql.Tx) error { // a requirement merged
		_, err := tx.Exec(`INSERT INTO pull_requests (req_id, head_branch, state) VALUES (?, 'foreman/x', 'merged')`, ReqID)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	tick()
	if got := head(); got != pending {
		t.Errorf("after a merge: HEAD %s, want %s", got, pending)
	}
	// The interval alone triggers it; a dirty tree is left alone and shown in status.
	testkit.WriteFile(t, filepath.Join(owner, "f1.txt"), "my edit\n")
	before := head()
	push()
	clk.Advance(31 * time.Minute)
	tick()
	if got := head(); got != before {
		t.Errorf("dirty tree: HEAD moved to %s", got)
	}
	src := server.Source{Work: a.Stores.Work, Clock: clk, Home: cfg.Home, Loc: time.UTC, Checkouts: func() []string { return window.CheckoutLines(cfg.Home) }}
	st, err := src.Snapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := client.Render(st, time.UTC)
	for _, w := range []string{"项目目录\n", "alpha", "项目目录落后 1 个提交、未更新：", "未提交"} {
		if !strings.Contains(got, w) {
			t.Errorf("status lacks %q:\n%s", w, got)
		}
	}
}
