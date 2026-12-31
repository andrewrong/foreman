package notifywire

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app/notifywire/chattest"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/privguard"
)

// These tests run the notify path against the real state machine: the asks
// are made by Transition (owner_trigger) and answered through the blueprint's
// OwnerAnswer, so "tap reaches state" is proven on the real thing. The notify
// packages cannot seed requirements themselves (C-01, MD-10).

func newStores(t *testing.T, start time.Time) (*sqlite.DB, *clock.Fake) {
	t.Helper()
	clk := clock.NewFake(start)
	s, err := sqlite.Open(context.Background(), t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s.Work, clk
}

// bpOf is the lifecycle code an owner's tap reaches, over db.
func bpOf(db *sqlite.DB, clk *clock.Fake) *bpapply.Blueprint {
	return &bpapply.Blueprint{DB: db, Clock: clk}
}

// openAsk creates requirement id and stores an open ask for it, as the columns
// of a program-raised ask look (the legacy owner_trigger path that used to make
// them is gone, D-263). It returns the ask id.
func openAsk(t *testing.T, db *sqlite.DB, id string, content ...*state.AskContent) string {
	t.Helper()
	chattest.InsertReq(t, db, chattest.SubmittedReq(id))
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
	chattest.Exec(t, db, `INSERT INTO asks (id, req_id, h_item, subject, what, changes, checked, options, recommended, status, sent_at, deadline, category, content) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'open', ?, ?, ?, ?)`, askID, id, hitem, id, first(c.What, hitem+": "+id+" needs a decision"), first(c.Changes, "nothing changes until you answer"), first(c.Checked, "test"), string(rawOpts), recommended, "2026-11-28T00:00:00.000000000Z", "2099-01-01T00:00:00.000000000Z", category, structured)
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

func TestNotifyTapReachesState(t *testing.T) {
	t.Parallel()
	db, clk := newStores(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	ctx := context.Background()
	askID, bp := chattest.BPAsk(t, db, clk, "R1")
	st := ask.Store{DB: db, Clock: clk}
	row, err := st.Get(ctx, askID)
	if err != nil {
		t.Fatal(err)
	}
	if err := row.Ask.Validate(); err != nil {
		t.Fatalf("an ask made by the state machine must pass the D-012 format: %v", err)
	}
	if got := chattest.BPState(t, db, "R1"); got != "hold_cost" {
		t.Fatalf("state = %q before the tap, want hold_cost", got)
	}
	an := ask.Answerer{Store: st, Deliver: bp.OwnerAnswer}
	res, err := an.Answer(ctx, askID, "drop")
	if err != nil || res.Stale {
		t.Fatalf("tap: %+v, %v", res, err)
	}
	if got := chattest.BPState(t, db, "R1"); got != "dropped" {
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
	t.Parallel()
	db, clk := newStores(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	st := ask.Store{DB: db, Clock: clk}
	chattest.BPAsk(t, db, clk, "R1")
	chattest.BPAsk(t, db, clk, "R2")
	third, bp := chattest.BPAsk(t, db, clk, "R3")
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
	t.Parallel()
	db, clk := newStores(t, time.Date(2026, 11, 28, 23, 0, 0, 0, time.UTC))
	ctx := context.Background()
	q, err := ask.ParseQuiet("22:00", "07:00", "")
	if err != nil {
		t.Fatal(err)
	}
	openAsk(t, db, "R1")
	chattest.Exec(t, db, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES ('remind', 'R1', 'R1', 'parked', 't')`)
	out := &recorder{}
	p := &ask.Pump{Store: ask.Store{DB: db, Clock: clk}, Out: out, Check: TextChecker(), Quiet: q, Clock: clk}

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
	t.Parallel()
	db, clk := newStores(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	openAsk(t, db, "R1")
	out := &recorder{fail: errors.New("down")}
	p := &ask.Pump{Store: ask.Store{DB: db, Clock: clk}, Out: out, Check: TextChecker(), Clock: clk}
	if _, err := p.Tick(context.Background()); err == nil {
		t.Fatal("failure not reported")
	}
	out.fail = nil
	if n, err := p.Tick(context.Background()); n != 1 || err != nil {
		t.Fatalf("retry: sent %d, %v", n, err)
	}
}
