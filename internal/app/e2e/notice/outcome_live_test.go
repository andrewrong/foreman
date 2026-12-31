package notice

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:owner-outcome-live-pushed (D-360): a deploy that makes a merged
// requirement live reaches the owner's Telegram as one line naming the version,
// through the real notify pump and the Telegram client, and never twice.
func TestOwnerOutcomeLivePushed(t *testing.T) {
	t.Parallel()
	var tg *FakeTelegram
	w := NewCIWorldTuned(t, NoSeed, func(cfg *app.Config) {
		tg = NewFakeTelegram(t, cfg.Clock)
		tg.Configure(t, cfg)
	})
	ctx := context.Background()
	SeedReq(t, w.App, w.Clk, "R-demo-1")
	err := w.App.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES ('R-demo-1', 'demo', '2026-01-01T00:00:00.000000000Z', 'sha-1', '["src/a.go"]')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := &livetrack.Tracker{DB: w.App.Stores.Work, Clock: w.Clk}
	if _, err := tr.MarkLive(ctx, "demo", "d1d1d1d9999", []string{"d1d1d1d9999", "sha-1"}); err != nil {
		t.Fatal(err)
	}

	n, _, err := w.App.SetupNotify(w.Cfg)
	if err != nil || n == nil {
		t.Fatalf("notification is off: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	wait := n.Start(cctx)
	defer func() { cancel(); wait() }()
	for i := 0; i < 100; i++ {
		w.Clk.AdvanceToNext(tgPump)
		runtime.Gosched()
	}
	untilSent(t, w, func() bool { return len(tg.Sent()) > 0 })
	for i := 0; i < 100; i++ { // later ticks must not send it again
		w.Clk.Advance(time.Minute)
		runtime.Gosched()
	}
	want := "R-demo-1 「add Sum」 已合并并上线，但 1 项验收未证明：A1"
	got := 0
	for _, m := range tg.Sent() {
		if strings.HasPrefix(m.Text, want) && strings.Contains(m.Text, "〔目标：") {
			got++
		}
	}
	if got != 1 {
		t.Fatalf("%d messages equal %q, want 1: %s", got, want, brief(tg.Sent()))
	}
}

// test:requirement-live-reaches-window (D-706): a window does not poll for its
// requirement; when it goes live the running daemon leaves a note in the
// mailbox of the project's requirement window, and nothing anywhere when the
// project has none.
func TestRequirementLiveReachesWindow(t *testing.T) {
	t.Parallel()
	w := NewCIWorldTuned(t, NoSeed, func(*app.Config) {})
	ctx := context.Background()
	mailbox := addReqWindow(t, w.Cfg.Home, "demo-req", "demo")
	SeedReq(t, w.App, w.Clk, "R-demo-1")
	SeedReq(t, w.App, w.Clk, "R-bare-2")
	err := w.App.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO req_live (req_id, project, merged_at, merge_sha, files) VALUES
			('R-demo-1', 'demo', '2026-01-01T00:00:00.000000000Z', 'sha-1', '["src/a.go"]'),
			('R-bare-2', 'bare', '2026-01-01T00:00:00.000000000Z', 'sha-2', '["src/a.go"]')`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	tr := &livetrack.Tracker{DB: w.App.Stores.Work, Clock: w.Clk}
	for project, sha := range map[string]string{"demo": "sha-1", "bare": "sha-2"} {
		if _, err := tr.MarkLive(ctx, project, "d1d1d1d9999", []string{"d1d1d1d9999", sha}); err != nil {
			t.Fatal(err)
		}
	}
	sv := Serve(t, w.App, w.Cfg, w.Clk, app.DefaultTick, nil)
	t.Cleanup(sv.Stop)
	<-sv.Ticks
	notes, _ := filepath.Glob(filepath.Join(mailbox, "*.note"))
	if len(notes) != 1 {
		t.Fatalf("%d notes in the project's window, want 1", len(notes))
	}
	raw, _ := os.ReadFile(notes[0])
	for _, want := range []string{"R-demo-1", "已", "上线"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("window note lacks %q:\n%s", want, raw)
		}
	}
	var unsent, main int
	Query(t, w.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'window_news' AND sent_at IS NULL`, &unsent)
	Query(t, w.App, `SELECT COUNT(*) FROM main_notes WHERE text LIKE '%R-bare-2%' OR text LIKE '%R-demo-1%'`, &main)
	if unsent != 0 || main != 0 {
		t.Errorf("unsent = %d, main notes = %d, want 0 and 0", unsent, main)
	}
}

// test:requirement-end-reaches-window (D-706): the other endings a window may
// be waiting for. A dropped requirement and a rejected draft are noted in the
// mailbox of the project's requirement window; a project without one gets
// nothing more, and a draft that names no requirement only reaches the owner.
func TestRequirementEndReachesWindow(t *testing.T) {
	t.Parallel()
	w := NewCIWorldTuned(t, NoSeed, func(*app.Config) {})
	ctx := context.Background()
	mailbox := addReqWindow(t, w.Cfg.Home, "demo-req", "demo")
	for _, id := range []string{"R-demo-1", "R-bare-2"} {
		SeedReq(t, w.App, w.Clk, id)
		m := blueprint.New()
		m.State, m.Branch = blueprint.Coding, "foreman/"+id
		bp, err := json.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		SqlExec(t, w.App, `UPDATE requirements SET bp = ? WHERE id = ?`, string(bp), id)
		if _, err := w.App.Cancel(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	inbox := lifecycle.InboxDir(w.Cfg.Home)
	for name, draft := range map[string]string{"demo-3.json": `{"req_id": "R-demo-3"}`, "bare-4.json": `{"req_id": "R-bare-4"}`, "junk.json": `not a draft`} {
		testkit.WriteFile(t, filepath.Join(inbox, name), draft)
	}
	sv := Serve(t, w.App, w.Cfg, w.Clk, app.DefaultTick, nil)
	t.Cleanup(sv.Stop)
	<-sv.Ticks
	sv.Step(app.DefaultTick)
	notes, _ := filepath.Glob(filepath.Join(mailbox, "*.note"))
	var got []string
	for _, n := range notes {
		raw, _ := os.ReadFile(n)
		got = append(got, string(raw))
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"R-demo-1 「add Sum」", "已放弃：cancelled by the development session",
		"R-demo-3 intake 已拒绝：", "inbox/rejected/demo-3.json.err.txt"} {
		if !strings.Contains(all, want) {
			t.Errorf("the window's notes lack %q:\n%s", want, all)
		}
	}
	if len(got) != 2 {
		t.Errorf("%d notes in the project's window, want 2:\n%s", len(got), all)
	}
	var unsent, main, owner int
	Query(t, w.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'window_news' AND sent_at IS NULL`, &unsent)
	Query(t, w.App, `SELECT COUNT(*) FROM main_notes WHERE text LIKE '%R-bare-%'`, &main)
	Query(t, w.App, `SELECT COUNT(*) FROM notify_queue WHERE kind = 'outcome_rejected'`, &owner)
	if unsent != 0 || main != 0 || owner != 3 {
		t.Errorf("unsent = %d, main notes = %d, owner lines = %d, want 0, 0 and 3", unsent, main, owner)
	}
}
