package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app/notifywire"
	"github.com/andrewrong/foreman/internal/app/notifywire/chattest"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

const markReq = "R-m-1"

// heldOnMark leaves a requirement waiting for the owner on one new allow mark,
// with the question the check stage would have asked.
func heldOnMark(t *testing.T, r *healthRig) (askID string) {
	t.Helper()
	return heldOnMarks(t, r, []leaks.Mark{{Rule: "generic-api-key", Hash: "h-1", File: "cfg.txt", Kind: "密钥", Line: 1}})
}

func heldOnMarks(t *testing.T, r *healthRig, marks []leaks.Mark) (askID string) {
	t.Helper()
	ctx := context.Background()
	req := submittedReq(markReq)
	req.Flow = model.FlowBlueprint
	mustInsertReq(t, r.app.Stores.Work, req)
	m := blueprint.New()
	m.State, m.Branch, m.Turns = blueprint.Checking, "foreman/"+markReq, 3
	m.Counters = map[string]int{"mark_rounds": 1} // the coder has had its round
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, r.app.Stores.Work, `UPDATE requirements SET bp = ? WHERE id = ?`, string(raw), markReq)
	refused := &integrate.MarkedRefusal{Refusal: &privguard.Refusal{}, Only: true,
		Marks: marks}
	question, offered, err := r.app.marks().Settle(ctx, "a", markReq, refused)
	if err != nil {
		t.Fatal(err)
	}
	detail := model.MarkAskPrefix + question
	if !offered {
		detail = model.MarkTooManyPrefix + question
	}
	if _, err := r.app.Sched.Drafts().Blueprint().Apply(ctx, markReq, blueprint.Event{Name: model.EventMarkAsk, Detail: detail}); err != nil {
		t.Fatal(err)
	}
	mustScan(t, r.app.Stores.Work, `SELECT id FROM asks WHERE req_id = ? AND status = 'open'`, []any{markReq}, &askID)
	return askID
}

// ownerTap is the owner's tap past the bot.
func ownerTap(r *healthRig) ask.Deliver { return notifywire.OwnerTap(chattest.Chat, r.app.ownerAnswer) }

// stillHeld fails unless nothing was approved and the question is still open.
func stillHeld(t *testing.T, r *healthRig, askID, after string) {
	t.Helper()
	st, _ := askRow(t, r.app, askID)
	if got := r.app.marks().Listing("a"); len(got) != 0 || st != "open" || bpState(t, r.app, markReq) != blueprint.HoldPrivacy {
		t.Fatalf("%s: approved %v, ask %s, state %s", after, got, st, bpState(t, r.app, markReq))
	}
}

// released fails unless the line is recorded as approved and the requirement
// went on to be checked again.
func released(t *testing.T, r *healthRig, askID string) {
	t.Helper()
	got := r.app.marks().Listing("a")
	st, ans := askRow(t, r.app, askID)
	if len(got) != 1 || !strings.Contains(got[0], "cfg.txt 第 1 行") || st != "answered" || ans != "mark_ok" ||
		bpState(t, r.app, markReq) != blueprint.Checking {
		t.Fatalf("approved %v, ask %s/%s, state %s", got, st, ans, bpState(t, r.app, markReq))
	}
}

// askingBot starts the bot with chat as the owner's and returns it once the
// question is out, with what its approve button carries.
func askingBot(t *testing.T, r *healthRig, chat int64) (api *chattest.Bot, data string, stop func()) {
	t.Helper()
	api = chattest.NewBot(t)
	secrets := t.TempDir()
	testkit.WriteFile(t, filepath.Join(secrets, "foreman."+notifywire.TokenName), chattest.Token)
	run, _, err := r.app.SetupNotify(Config{Home: shortHome(t), SecretsDir: secrets, Clock: r.clk, Logf: t.Logf,
		Notify: schema.Notify{ChatID: chat}, TelegramURL: api.URL(), TelegramMinInterval: -1})
	if err != nil || run == nil {
		t.Fatalf("notify is off: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	wait := run.Start(ctx)
	stop = func() { cancel(); wait() }
	api.Await(t, "the question", func() bool { return len(api.Sent()) > 0 })
	for _, b := range api.Buttons(0) {
		if label, d, _ := strings.Cut(b, "="); strings.Contains(label, "放行") {
			data = d
		}
	}
	if data == "" {
		stop()
		t.Fatalf("buttons %v", api.Buttons(0))
	}
	return api, data, stop
}

// test:allow-mark-owner-telegram-tap (D-709): the owner's button tap, as the
// bot client receives it, records the lines and resumes the requirement; the
// same tap from another chat does nothing.
func TestAllowMarkOwnerTelegramTap(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	askID := heldOnMark(t, r)
	api, data, stop := askingBot(t, r, chattest.Chat)
	t.Cleanup(stop)

	api.Tap(1, chattest.Chat+1, data)
	api.Await(t, "the foreign tap to be read", func() bool {
		polls := api.Polls()
		return len(polls) > 0 && polls[len(polls)-1] > 1
	})
	stillHeld(t, r, askID, "a tap from another chat")

	api.Tap(2, chattest.Chat, data)
	api.Await(t, "the tap to be answered", func() bool { return len(api.Answered()) > 0 })
	released(t, r, askID)
}

// test:allow-mark-owner-web-answer (D-709): any process of the owner's user can
// post to the web console and to the daemon's socket, so "it is fake, let it
// pass" is refused there and on the command line; "it is real" only makes things
// stricter and is taken.
func TestAllowMarkOwnerWebAnswer(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	askID := heldOnMark(t, r)
	// The daemon's route, which the console forwards to and which any process of
	// this user can reach.
	handler := server.Source{Work: r.app.Stores.Work, Clock: r.clk, WebOp: r.app.WebOpHook(r.clk)}.Handler()
	post := func(option string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, server.WebOpPath("answer"),
			strings.NewReader(`{"ask":"`+askID+`","option":"`+option+`"}`)))
		return w
	}
	if w := post("mark_ok"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "请在 Telegram") {
		t.Fatalf("console: %d %s", w.Code, w.Body)
	}
	stillHeld(t, r, askID, "the console")
	if _, err := r.app.Answer(context.Background(), askID, "mark_ok", "", ""); err == nil || !strings.Contains(err.Error(), "请在 Telegram") {
		t.Fatalf("command line: %v", err)
	}
	stillHeld(t, r, askID, "the command line")
	if w := post("mark_real"); w.Code != http.StatusOK {
		t.Fatalf("real: %d %s", w.Code, w.Body)
	}
	if st := bpState(t, r.app, markReq); st != blueprint.Queued || len(r.app.marks().Listing("a")) != 0 {
		t.Fatalf("after real: state %s", st)
	}
}

// places are n marked lines of one file name.
func places(n int, file string) (out []leaks.Mark) {
	for i := range n {
		out = append(out, leaks.Mark{Rule: "generic-api-key", Hash: fmt.Sprintf("h-%d", i), File: file, Kind: "密钥", Line: i + 1})
	}
	return out
}

// test:allow-mark-button-only-for-what-is-shown (D-709): the approval is offered
// only when every place it covers is in the question as it is sent.
func TestAllowMarkButtonOnlyForWhatIsShown(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		marks   []leaks.Mark
		offered bool
	}{
		"ten places":     {places(10, "cfg.txt"), true},
		"eleven places":  {places(11, "cfg.txt"), false},
		"ten long names": {places(10, strings.Repeat("deep/", 60)+"cfg.txt"), false},
		// D-721: a private key whose end cannot be told.
		"key without an end": {[]leaks.Mark{{Rule: "P1/private-key", Hash: "h-1", File: "cfg.txt", Kind: "private-key", Line: 1, Open: true}}, false},
	} {
		r := newHealthRig(t)
		askID := heldOnMarks(t, r, c.marks)
		var what, opts string
		mustScan(t, r.app.Stores.Work, `SELECT what, options FROM asks WHERE id = ?`, []any{askID}, &what, &opts)
		if got := strings.Contains(opts, `"mark_ok"`); got != c.offered || !strings.Contains(opts, `"mark_real"`) {
			t.Errorf("%s: options %s", name, opts)
		}
		if c.offered {
			for _, m := range c.marks {
				if !strings.Contains(what, fmt.Sprintf("%s 第 %d 行", m.File, m.Line)) {
					t.Errorf("%s: line %d is not shown:\n%s", name, m.Line, what)
				}
			}
			continue
		}
		why := "coder 必须减少标记处"
		if c.marks[0].Open {
			why = "找不到私钥的结尾"
		}
		if !strings.Contains(what, why) || !strings.Contains(what, "不能放行") {
			t.Errorf("%s: %s", name, what)
		}
		if err := ownerTap(r)(context.Background(), markReq, askID, "mark_ok"); err == nil || len(r.app.marks().Listing("a")) != 0 {
			t.Errorf("%s: approved unshown lines: %v", name, err)
		}
	}
}

// test:allow-mark-real-revokes (D-709): an approval whose transition failed does
// not outlive "it is real".
func TestAllowMarkRealRevokes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newHealthRig(t)
	askID := heldOnMark(t, r)
	if err := ownerTap(r)(ctx, markReq, "Q-gone-9", "mark_ok"); err == nil {
		t.Fatal("the transition of an unknown ask worked")
	}
	if got := r.app.marks().Listing("a"); len(got) != 1 {
		t.Fatalf("the failed tap left no approval to revoke: %v", got)
	}
	if err := ownerTap(r)(ctx, markReq, askID, "mark_real"); err != nil {
		t.Fatal(err)
	}
	if got := r.app.marks().Listing("a"); len(got) != 0 {
		t.Errorf("still approved: %v", got)
	}
}

// test:allow-mark-group-chat-cannot-approve (D-709): a tap counts for the
// approval only in the owner's private chat, by the owner.
func TestAllowMarkGroupChatCannotApprove(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ chat, from int64 }{
		"a group":                          {-chattest.Chat, chattest.Chat},
		"another user in the private chat": {chattest.Chat, chattest.Chat + 1},
	} {
		r := newHealthRig(t)
		askID := heldOnMark(t, r)
		api, data, stop := askingBot(t, r, c.chat)
		defer stop()
		api.TapFrom(1, c.chat, c.from, data)
		api.Await(t, "the tap to be read", func() bool {
			polls := api.Polls()
			return len(polls) > 0 && polls[len(polls)-1] > 1
		})
		stillHeld(t, r, askID, name)
	}
}

// test:allow-mark-late-real-revokes (D-720): after "it is fake" the message
// keeps one button, "it is real". Tapped before the merge it takes the approval
// back and sends the requirement back; the reply says when the content was
// already pushed, or is merged. More taps and "it is fake" then change nothing.
func TestAllowMarkLateRealRevokes(t *testing.T) {
	t.Parallel()
	const run = `INSERT INTO runs (id, req_id, role, status, scope, spec_version, dir, config_rev, input, started_at) VALUES ('ci', 'R-m-1', 'ci_watch', 'ended', 'requirement', 1, 'd', 0, '{}', '2099-01-01T00:00:00.000000000Z')`
	for name, c := range map[string]struct {
		state, sql, reply, after string
		approved                 int
	}{
		"not pushed":        {"checking", "", "已撤销放行", "queued", 0},
		"open pull request": {"merging", run, "已经推送", "queued", 0},
		"merged":            {"done", "", "已经合并", "done", 1},
		"merge request out": {"merging", `UPDATE requirements SET bp = json_set(bp, '$.merge_sent', 1)`, "再点一次", "merging", 1},
	} {
		r := newHealthRig(t)
		askID := heldOnMark(t, r)
		api, fake, stop := askingBot(t, r, chattest.Chat)
		defer stop()
		n := int64(0)
		tap := func(data string) string {
			n++
			before := len(api.Edits())
			api.Tap(n, chattest.Chat, data)
			api.Await(t, "the reply", func() bool { return len(api.Edits()) > before })
			return api.EditText(before)
		}
		tap(fake)
		released(t, r, askID)
		left := api.EditButtons(0)
		if len(left) != 1 || !strings.Contains(left[0], "是真的") {
			t.Fatalf("%s: buttons left after the approval: %v", name, left)
		}
		_, real, _ := strings.Cut(left[0], "=")
		mustExec(t, r.app.Stores.Work, `UPDATE requirements SET bp = json_set(bp, '$.state', ?)`, c.state)
		if c.sql != "" {
			mustExec(t, r.app.Stores.Work, c.sql)
		}
		n++
		api.TapFrom(n, chattest.Chat, chattest.Chat+1, real)
		api.Await(t, "the foreign tap to be read", func() bool { p := api.Polls(); return p[len(p)-1] > n })
		if len(api.Edits()) != 1 || len(r.app.marks().Listing("a")) != 1 {
			t.Fatalf("%s: a tap by someone else was taken", name)
		}
		reply := tap(real)
		if !strings.Contains(reply, c.reply) || strings.Contains(reply, "更换") != (name != "not pushed") {
			t.Errorf("%s: reply %q", name, reply)
		}
		for range 2 {
			if got := r.app.marks().Listing("a"); len(got) != c.approved || bpState(t, r.app, markReq) != c.after {
				t.Errorf("%s: approved %v, state %s", name, got, bpState(t, r.app, markReq))
			}
			tap(real)
			tap(fake)
		}
	}
}

// test:allow-mark-old-question-is-asked-again (D-720): a tap on a question an
// earlier release asked approves nothing; the owner is told, and the check,
// which asks the full question, runs again.
func TestAllowMarkOldQuestionIsAskedAgain(t *testing.T) {
	t.Parallel()
	r := newHealthRig(t)
	askID := heldOnMark(t, r)
	mustExec(t, r.app.Stores.Global, `UPDATE meta SET value = json_remove(value, '$.Full') WHERE key LIKE 'privacy.mark.ask.%'`)
	api, fake, stop := askingBot(t, r, chattest.Chat)
	defer stop()
	api.Tap(1, chattest.Chat, fake)
	api.Await(t, "the reply", func() bool { return len(api.Edits()) > 0 })
	st, _ := askRow(t, r.app, askID)
	if got := r.app.marks().Listing("a"); len(got) != 0 || st != "moot" || bpState(t, r.app, markReq) != blueprint.Checking {
		t.Errorf("approved %v, ask %s, state %s", got, st, bpState(t, r.app, markReq))
	}
	if reply := api.EditText(0); !strings.Contains(reply, "没有放行") || len(api.EditButtons(0)) != 0 {
		t.Errorf("reply %q, buttons %v", reply, api.EditButtons(0))
	}
}
