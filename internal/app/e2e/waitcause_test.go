package e2e

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:wait-cause-names-the-unserved-project (D-729): a queued requirement of a
// project whose OB-8 baseline fails is shown by `foreman req`, `foreman status`
// and the web's data with that cause, never as a wait for model quota; the
// owner and the project's window mailbox are told once per cause, and the cause
// goes when the project is served again.
func TestWaitCauseNamesTheUnservedProject(t *testing.T) {
	const reqID = "R-p-1" // the id names its project, as a real one does
	s := kit.NewScenarioSeeded(t, func(t *testing.T, a *app.App, clk clock.Clock) { kit.SeedReq(t, a, clk, reqID) })
	ctx := context.Background()
	terms := app.TermsPath(s.F.Home)
	win := filepath.Join(s.Cfg.Home, "windows", "p-req")
	testkit.WriteFile(t, filepath.Join(win, "window.toml"), "kind = \"req\"\ncwd = \""+t.TempDir()+"\"\nproject = \"p\"\n")
	good, err := os.ReadFile(terms)
	if err != nil {
		t.Fatal(err)
	}
	onboard := func() {
		t.Helper()
		if _, err := s.App.OnboardCommand(ctx, "p"); err != nil {
			t.Fatal(err)
		}
	}
	shown := func() (req, status, web string) {
		t.Helper()
		v, err := livetrack.Load(ctx, s.App.Stores.Work, reqID)
		if err != nil {
			t.Fatal(err)
		}
		req = livetrack.Render(v, s.Clk.Now(), time.UTC)
		rec := httptest.NewRecorder()
		s.App.StatusViews(s.Cfg, s.Cfg.Home).Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, server.StatusPath, nil))
		var st server.Status
		if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil || len(st.Requirements) != 1 {
			t.Fatalf("status: %v %s", err, rec.Body)
		}
		return req, client.Render(st, time.UTC), st.Requirements[0].WaitCause
	}
	count := func() (owner, mail int) {
		t.Helper()
		if err := s.App.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT count(*) FROM notify_queue WHERE kind = 'outcome_stall' AND message LIKE '%OB-8%' AND message LIKE '%' || ? || '%'`, reqID).Scan(&owner)
		}); err != nil {
			t.Fatal(err)
		}
		notes, _ := filepath.Glob(filepath.Join(win, "mailbox", "*.note"))
		return owner, len(notes)
	}

	testkit.WriteFile(t, terms, "example\n") // a word of the seeded default branch: OB-8 fails
	onboard()
	s.Tick()
	req, status, web := shown()
	for name, text := range map[string]string{"req": req, "status": status, "web": web} {
		if !strings.Contains(text, "项目未被服务：OB-8 隐私基线未通过") || !strings.Contains(text, "由 owner 修复或从词表删除该词") || strings.Contains(text, "模型额度") {
			t.Errorf("%s does not name the true cause:\n%s", name, text)
		}
	}

	path := os.Getenv("PATH")
	t.Setenv("PATH", path)
	tickStalls := func(cfg app.Config) {
		_ = os.Setenv("PATH", "") // no claude: the window cannot be running
		defer func() { _ = os.Setenv("PATH", path) }()
		s.App.TickStalls(ctx, cfg)
	}
	cfg := s.Cfg
	cfg.Notify.StallAfter, cfg.Notify.StallRemindAfter = schema.Duration(time.Hour), schema.Duration(12*time.Hour)
	tickStalls(cfg) // first seen
	s.Clk.Advance(2 * time.Hour)
	tickStalls(cfg)
	onboard() // a retry of the same cause; GitHub's reading is stale by now, so OB-7 waits for a later try
	tickStalls(cfg)
	if owner, mail := count(); owner != 1 || mail != 1 {
		t.Fatalf("owner notices %d, window notes %d; want one each", owner, mail)
	}

	// Another item fails too: a new cause, shown and told.
	s.Gh.Set(func() { s.Gh.NoSecretScan = true })
	s.Tick() // a fresh GitHub reading, so OB-7 fails for what the repository holds
	onboard()
	s.Tick()
	if _, _, web = shown(); !strings.Contains(web, "OB-7") || !strings.Contains(web, "OB-8") {
		t.Errorf("the cause did not follow the checks: %q", web)
	}
	tickStalls(cfg)
	tickStalls(cfg)
	if owner, mail := count(); owner != 2 || mail != 2 {
		t.Fatalf("after the cause changed: owner notices %d, window notes %d; want two each", owner, mail)
	}

	// Both repaired: the requirement starts and no cause is left behind.
	if err := os.WriteFile(terms, good, 0o600); err != nil {
		t.Fatal(err)
	}
	s.Gh.Set(func() { s.Gh.NoSecretScan = false })
	onboard()
	s.Tick()
	if req, _, web = shown(); web != "" || strings.Contains(req, "项目未被服务") {
		t.Errorf("served again, still shown: %q\n%s", web, req)
	}
}
