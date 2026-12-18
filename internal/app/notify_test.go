package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// These tests run the notify path against the real state machine: the asks
// are made by Transition (owner_trigger) and answered through ownerAnswer, so
// "tap reaches state" is proven on the real thing. The notify packages cannot
// seed requirements themselves (C-01, MD-10).

func notifyApp(t *testing.T, start time.Time) (*App, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(start)
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return &App{Stores: s, Engine: state.NewEngine(clk, state.Config{})}, clk
}

// submittedReq is a submitted size-s requirement with one acceptance.
func submittedReq(id string) model.Requirement {
	return model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
		Spec: model.Spec{Title: "t", Goal: "g", Change: []string{"c"},
			Outcome: []model.Acceptance{{ID: "A1", EARS: "e", Verify: model.VerifyTest, VerifyDetail: "d", SandboxOK: true}}}}
}

// openAsk creates requirement id and stores an open ask for it, as the columns
// of a program-raised ask look (the legacy owner_trigger path that used to make
// them is gone, D-263). It returns the ask id.
func openAsk(t *testing.T, a *App, id string, content ...*state.AskContent) string {
	t.Helper()
	mustInsertReq(t, a.Stores.Work, submittedReq(id))
	c := askOf(content)
	hitem := c.HItem
	if hitem == "" {
		hitem = "H5"
	}
	opts := c.Options
	if len(opts) == 0 {
		opts = askOf(nil).Options
	}
	recommended := c.Recommended
	if recommended == "" {
		recommended = opts[0].ID
	}
	rawOpts, err := json.Marshal(opts)
	if err != nil {
		t.Fatal(err)
	}
	var structured any
	if c.Title != "" || c.Situation != "" || len(c.Facts) > 0 || len(c.Inferred) > 0 {
		facts := c.Facts
		if facts == nil {
			facts = []state.AskFact{}
		}
		inferred := c.Inferred
		if inferred == nil {
			inferred = []string{}
		}
		raw, err := json.Marshal(map[string]any{"title": c.Title, "situation": c.Situation, "facts": facts, "inferred": inferred})
		if err != nil {
			t.Fatal(err)
		}
		structured = string(raw)
	}
	var category any
	if c.Category != "" {
		category = c.Category
	} else if cat := model.HItemCategory(hitem); cat != "" {
		category = cat
	}
	first := func(vals ...string) string {
		for _, v := range vals {
			if v != "" {
				return v
			}
		}
		return ""
	}
	askID := "Q-" + strings.TrimPrefix(id, "R-") + "-1"
	mustExec(t, a.Stores.Work, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline, category, content) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?, ?, ?)`, askID, id, hitem, id, first(c.What, hitem+": "+id+" needs a decision"), first(c.Changes, "nothing changes until you answer"), first(c.Checked, "test"), string(rawOpts), recommended, "2026-11-28T00:00:00.000000000Z", "2099-01-01T00:00:00.000000000Z", category, structured)
	return askID
}

// askOf is the ask content of openAsk: the given one, else an H1 ask with
// resume, replan and terminate. H5 and H7 are no longer sent to the owner
// (D-110 2), so the default is not one of those.
func askOf(content []*state.AskContent) *state.AskContent {
	if len(content) > 0 && content[0] != nil {
		return content[0]
	}
	return &state.AskContent{HItem: "H1", Options: []state.AskOption{{ID: "resume", Label: "resume"}, {ID: "replan", Label: "replan"}, {ID: "drop", Label: "terminate requirement"}}}
}

// bpAsk makes blueprint requirement id and drives it to hold_cost, which opens
// an owner ask (H4, cost) with a drop option; it returns the ask id and the blueprint that
// answers it (the real lifecycle code, as ownerAnswer reaches it).
func bpAsk(t *testing.T, a *App, clk *clock.Fake, id string) (string, *lifecycle.Blueprint) {
	t.Helper()
	ctx := context.Background()
	r := submittedReq(id)
	r.Flow = model.FlowBlueprint
	mustInsertReq(t, a.Stores.Work, r)
	bp := &lifecycle.Blueprint{DB: a.Stores.Work, Clock: clk, Head: func(context.Context, string) (string, error) { return "h1", nil }}
	m := blueprint.New()
	m.State, m.RepairRounds, m.Turns, m.NextSession, m.Branch = blueprint.Queued, 1, 57, "continue", "foreman/"+id
	m.CostByRole = map[string]float64{"coder": 5.4, "intake": 0.3}
	m.CostRaises = 1 // D-299: the first breach is raised by itself, this one is the second
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, a.Stores.Work, `UPDATE requirements SET bp = ? WHERE id = ?`, string(raw), id)
	// dispatch finds the cost over the cap and opens the H4 ask
	if _, err := bp.Apply(ctx, id, blueprint.Event{Name: "dispatch", DepsDone: true, LeaseOK: true, SessionID: id + "/c1"}); err != nil {
		t.Fatal(err)
	}
	var askID string
	mustScan(t, a.Stores.Work, `SELECT id FROM asks WHERE req_id = ? AND status = 'open'`, []any{id}, &askID)
	return askID, bp
}

func bpState(t *testing.T, a *App, id string) (st string) {
	t.Helper()
	mustScan(t, a.Stores.Work, `SELECT COALESCE(json_extract(bp, '$.state'), '') FROM requirements WHERE id = ?`, []any{id}, &st)
	return st
}

func TestNotifyTapReachesState(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	askID, bp := bpAsk(t, a, clk, "R1")
	st := ask.Store{DB: a.Stores.Work, Clock: clk}
	row, err := st.Get(ctx, askID)
	if err != nil {
		t.Fatal(err)
	}
	if err := row.Ask.Validate(); err != nil {
		t.Fatalf("an ask made by the state machine must pass the D-012 format: %v", err)
	}
	if got := bpState(t, a, "R1"); got != "hold_cost" {
		t.Fatalf("state = %q before the tap, want hold_cost", got)
	}
	an := ask.Answerer{Store: st, Deliver: bp.OwnerAnswer}
	res, err := an.Answer(ctx, askID, "drop")
	if err != nil || res.Stale {
		t.Fatalf("tap: %+v, %v", res, err)
	}
	if got := bpState(t, a, "R1"); got != "dropped" {
		t.Errorf("state = %q after [drop]: the owner_answer did not reach the state machine", got)
	}
	if row, _ = st.Get(ctx, askID); row.Status != "answered" || row.Answer != "drop" {
		t.Errorf("ask row %+v", row.Ask)
	}
	if res, err := an.Answer(ctx, askID, "resume"); err != nil || !res.Stale || !strings.Contains(res.Summary(), "已处理") {
		t.Errorf("second tap: %+v, %v; want stale", res, err)
	}
	if _, err := an.Answer(ctx, "Q-none", "drop"); !errors.Is(err, ask.ErrUnknownAsk) {
		t.Errorf("unknown ask: %v", err)
	}
}

func TestAskCountsSingleSource(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	st := ask.Store{DB: a.Stores.Work, Clock: clk}
	bpAsk(t, a, clk, "R1")
	bpAsk(t, a, clk, "R2")
	third, bp := bpAsk(t, a, clk, "R3")
	if _, err := (ask.Answerer{Store: st, Deliver: bp.OwnerAnswer}).Answer(context.Background(), third, "drop"); err != nil {
		t.Fatal(err)
	}
	n, err := st.OpenCount(context.Background())
	unsent, uerr := st.Unsent(context.Background())
	if err != nil || uerr != nil || n != 2 || len(unsent) != n {
		t.Fatalf("OpenCount = %d, Unsent = %d asks (%v, %v); want 2 and the same two", n, len(unsent), err, uerr)
	}
}

type recorder struct {
	asks, texts []string
	fail        error
}

func (r *recorder) SendAsk(_ context.Context, a ask.Ask, _ privguard.Checked, _ []privguard.Checked) error {
	if r.fail != nil {
		return r.fail
	}
	r.asks = append(r.asks, a.ID)
	return nil
}

func (r *recorder) SendText(_ context.Context, s privguard.Checked) error {
	r.texts = append(r.texts, s.String())
	return nil
}

func TestNotifyQuietHoursQueue(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 23, 0, 0, 0, time.UTC))
	ctx := context.Background()
	q, err := ask.ParseQuiet("22:00", "07:00", "")
	if err != nil {
		t.Fatal(err)
	}
	openAsk(t, a, "R1")
	mustExec(t, a.Stores.Work, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', 'parked', 't')`)
	out := &recorder{}
	p := &ask.Pump{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Out: out, Check: ownerTextChecker(t.TempDir()), Quiet: q, Clock: clk}

	if n, err := p.Tick(ctx); n != 0 || err != nil {
		t.Fatalf("inside quiet hours: sent %d, %v", n, err)
	}
	clk.Advance(7 * time.Hour) // 06:00, still quiet
	if n, _ := p.Tick(ctx); n != 0 {
		t.Fatalf("06:00: sent %d", n)
	}
	clk.Advance(time.Hour) // 07:00
	if n, err := p.Tick(ctx); n != 2 || err != nil {
		t.Fatalf("after quiet hours: sent %d, %v; want the ask and the notice", n, err)
	}
	if len(out.asks) != 1 || len(out.texts) != 1 {
		t.Fatalf("sent asks=%v texts=%v", out.asks, out.texts)
	}
	if n, _ := p.Tick(ctx); n != 0 {
		t.Fatalf("second tick re-sent %d", n)
	}
}

func TestNotifyRetriesFailedSend(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	openAsk(t, a, "R1")
	out := &recorder{fail: errors.New("down")}
	p := &ask.Pump{Store: ask.Store{DB: a.Stores.Work, Clock: clk}, Out: out, Check: ownerTextChecker(t.TempDir()), Clock: clk}
	if _, err := p.Tick(context.Background()); err == nil {
		t.Fatal("failure not reported")
	}
	out.fail = nil
	if n, err := p.Tick(context.Background()); n != 1 || err != nil {
		t.Fatalf("retry: sent %d, %v", n, err)
	}
}

func TestNotifyOffLines(t *testing.T) {
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	home := t.TempDir()
	cfg := Config{Home: home, Clock: clk, SecretsDir: t.TempDir()}
	run, c, err := a.SetupNotify(cfg)
	if err != nil || run != nil || !strings.Contains(c.String(), "off: no chat_id") {
		t.Fatalf("no notify.toml: %v %v %v", run, c, err)
	}
	cfg.Notify.ChatID = 5
	run, c, err = a.SetupNotify(cfg)
	if err != nil || run != nil || !strings.Contains(c.String(), "off: no foreman.telegram.token") {
		t.Fatalf("no token file: %v %v %v", run, c, err)
	}
	run.Start(context.Background())() // a nil run is a no-op
}

// mustExec runs one write statement on db and fails the test when it errors.
func mustExec(t *testing.T, db *sqlite.DB, q string, args ...any) {
	t.Helper()
	err := db.Write(context.Background(), func(tx *sql.Tx) error { _, err := tx.Exec(q, args...); return err })
	if err != nil {
		t.Fatal(err)
	}
}

// mustScan reads one row of q from db into dest and fails the test when it errors.
func mustScan(t *testing.T, db *sqlite.DB, q string, args []any, dest ...any) {
	t.Helper()
	err := db.Read(context.Background(), func(tx *sql.Tx) error { return tx.QueryRow(q, args...).Scan(dest...) })
	if err != nil {
		t.Fatal(err)
	}
}

// mustColumn returns the first column of every row of q, in order.
func mustColumn[T any](t *testing.T, db *sqlite.DB, q string, args ...any) (out []T) {
	t.Helper()
	err := db.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var v T
			if err := rows.Scan(&v); err != nil {
				return err
			}
			out = append(out, v)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// mustInsertReq stores req through the sanctioned writer (C-01) and fails the test on error.
func mustInsertReq(t *testing.T, db *sqlite.DB, req model.Requirement) {
	t.Helper()
	if err := state.InsertRequirement(context.Background(), db, req); err != nil {
		t.Fatal(err)
	}
}
