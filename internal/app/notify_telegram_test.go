package app

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/notify/telegram"
	"github.com/andrewrong/foreman/internal/privguard"
)

const (
	testToken = "123456:test-token-that-must-never-be-logged"
	ownerChat = int64(777)
	testWait  = 10 * time.Second // hard bound for every wait in this file
)

// fakeAPI is a fake Telegram Bot API: the library's server URL points at it.
type fakeAPI struct {
	srv *httptest.Server

	mu       sync.Mutex
	updates  []json.RawMessage // queued, delivered once the offset allows
	ids      []int64
	polls    []int64 // offset of every getUpdates request
	sent     []map[string]any
	edits    []map[string]any
	answered []map[string]any
	wake     chan struct{}

	// Strictness (D-199): sendMessage refuses text over 4096 UTF-16 units like
	// the real API; faults are injected failures, consumed one per sendMessage.
	faults []fault
	reqs   int // sendMessage requests, accepted or not
}

// fault is an injected sendMessage failure.
type fault struct {
	code int
	desc string
}

// refuse is the failure to answer a sendMessage with, or nil to accept it.
func (f *fakeAPI) refuse(in map[string]any) *fault {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs++
	if len(f.faults) > 0 {
		inj := f.faults[0]
		f.faults = f.faults[1:]
		return &inj
	}
	if text, _ := in["text"].(string); utf16Units(text) > 4096 {
		return &fault{http.StatusBadRequest, "Bad Request: message is too long"}
	}
	return nil
}

func utf16Units(s string) int {
	n := 0
	for _, r := range s {
		n++
		if r >= 0x10000 {
			n++
		}
	}
	return n
}

func newFakeAPI(t *testing.T) *fakeAPI {
	f := &fakeAPI{wake: make(chan struct{}, 100)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeAPI) handle(w http.ResponseWriter, r *http.Request) {
	// The library posts multipart forms; structured fields (reply_markup) are
	// JSON text inside a form value.
	in := map[string]any{}
	if err := r.ParseMultipartForm(1 << 20); err == nil {
		for k, v := range r.MultipartForm.Value {
			var parsed any
			if json.Unmarshal([]byte(v[0]), &parsed) == nil {
				in[k] = parsed
			} else {
				in[k] = v[0]
			}
		}
	}
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	reply := func(result any) {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}
	if !strings.Contains(r.URL.Path, "/bot"+testToken+"/") {
		http.Error(w, `{"ok":false,"error_code":401,"description":"Unauthorized"}`, http.StatusUnauthorized)
		return
	}
	switch method {
	case "getUpdates":
		off, _ := in["offset"].(float64)
		f.mu.Lock()
		f.polls = append(f.polls, int64(off))
		f.mu.Unlock()
		for {
			f.mu.Lock()
			var out []json.RawMessage
			for i, id := range f.ids {
				if id >= int64(off) {
					out = append(out, f.updates[i])
				}
			}
			f.mu.Unlock()
			if len(out) > 0 {
				reply(out)
				return
			}
			select { // long poll: wait for a new update or for the client to go away
			case <-f.wake:
			case <-r.Context().Done():
				return
			}
		}
	case "sendMessage":
		if inj := f.refuse(in); inj != nil {
			w.WriteHeader(inj.code)
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": inj.code, "description": inj.desc})
			return
		}
		f.mu.Lock()
		f.sent = append(f.sent, in)
		f.mu.Unlock()
		reply(map[string]any{"message_id": 100 + len(f.sent), "date": 1, "chat": map[string]any{"id": ownerChat, "type": "private"}})
	case "editMessageText":
		f.mu.Lock()
		f.edits = append(f.edits, in)
		f.mu.Unlock()
		reply(true)
	case "answerCallbackQuery":
		f.mu.Lock()
		f.answered = append(f.answered, in)
		f.mu.Unlock()
		reply(true)
	default:
		reply(true)
	}
}

// tap queues a callback_query update from chat for ask option.
func (f *fakeAPI) tap(updateID, chat int64, data string) {
	u, _ := json.Marshal(map[string]any{
		"update_id": updateID,
		"callback_query": map[string]any{
			"id": "cb" + strconv.FormatInt(updateID, 10), "from": map[string]any{"id": chat, "is_bot": false, "first_name": "o"},
			"data":    data,
			"message": map[string]any{"message_id": 101, "date": 1, "chat": map[string]any{"id": chat, "type": "private"}, "text": "old"},
		},
	})
	f.mu.Lock()
	f.updates, f.ids = append(f.updates, u), append(f.ids, updateID)
	f.mu.Unlock()
	f.wake <- struct{}{}
}

func (f *fakeAPI) count(sel func(*fakeAPI) int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return sel(f)
}

// await polls cond, but only through ctx: no sleeping, hard deadline.
func await(t *testing.T, f *fakeAPI, what string, cond func(*fakeAPI) bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testWait)
	defer cancel()
	for {
		f.mu.Lock()
		ok := cond(f)
		f.mu.Unlock()
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}

type rig struct {
	t      *testing.T
	api    *fakeAPI
	app    *App
	clk    *clock.Fake
	st     ask.Store
	offset string
	askID  string
}

func newRig(t *testing.T) *rig {
	t.Helper()
	a, clk := notifyApp(t, time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC))
	return &rig{t: t, api: newFakeAPI(t), app: a, clk: clk, st: ask.Store{DB: a.Stores.Work, Clock: clk},
		offset: filepath.Join(t.TempDir(), "offset"), askID: openAsk(t, a, "R1")}
}

// notifier builds a Notifier whose answers go through the real state machine.
func (r *rig) notifier() *telegram.Notifier {
	n, err := telegram.New(telegram.Config{Token: testToken, ChatID: ownerChat, ServerURL: r.api.srv.URL, OffsetFile: r.offset,
		Answerer: ask.Answerer{Store: r.st, Deliver: r.app.ownerAnswer}, Check: ownerTextChecker(r.t.TempDir())})
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

// run starts polling and returns a stop function that waits for Run to end.
func (r *rig) run(n *telegram.Notifier) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { n.Run(ctx); close(done) }()
	return func() {
		cancel()
		tctx, tcancel := context.WithTimeout(context.Background(), testWait)
		defer tcancel()
		select {
		case <-done:
		case <-tctx.Done():
			r.t.Error("Run did not stop")
		}
	}
}

// answeredWith is the answer stored on the rig's ask ("" while open).
func (r *rig) answeredWith() string {
	row, err := r.st.Get(context.Background(), r.askID)
	if err != nil {
		r.t.Fatal(err)
	}
	return row.Answer
}

func TestTelegramAskMessage(t *testing.T) {
	r := newRig(t)
	n := r.notifier()
	p := &ask.Pump{Store: r.st, Out: n, Check: ownerTextChecker(t.TempDir()), Clock: r.clk}
	if sent, err := p.Tick(context.Background()); sent != 1 || err != nil {
		t.Fatalf("tick: %d %v", sent, err)
	}
	if len(r.api.sent) != 1 {
		t.Fatalf("%d messages", len(r.api.sent))
	}
	m := r.api.sent[0]
	text, _ := m["text"].(string)
	for _, want := range []string{r.askID, "What:", "Changes:", "Checked:", "Recommended:"} {
		if !strings.Contains(text, want) {
			t.Errorf("message lacks %q: %s", want, text)
		}
	}
	if int64(m["chat_id"].(float64)) != ownerChat {
		t.Errorf("chat_id = %v", m["chat_id"])
	}
	buttons := m["reply_markup"].(map[string]any)["inline_keyboard"].([]any)[0].([]any)
	if len(buttons) != 3 { // resume, replan, terminate requirement
		t.Fatalf("%d buttons", len(buttons))
	}
	first := buttons[0].(map[string]any)
	if first["callback_data"] != "ask|"+r.askID+"|resume" || !strings.Contains(first["text"].(string), "resume") {
		t.Errorf("first button %v", first)
	}
	if sent, _ := p.Tick(context.Background()); sent != 0 {
		t.Errorf("ask re-sent on the next tick")
	}
}

func TestTelegramTapAnswersAndClosesMessage(t *testing.T) {
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.tap(10, ownerChat, "ask|"+r.askID+"|drop")
	await(t, r.api, "edit", func(f *fakeAPI) bool { return len(f.edits) == 1 })

	if got := r.answeredWith(); got != "drop" {
		t.Fatalf("answer in state = %q", got)
	}
	if h := reqHold(t, r.app, "R1"); h != "none" {
		t.Errorf("requirement hold = %q: the tap did not reach Transition", h)
	}
	e := r.api.edits[0]
	if !strings.Contains(e["text"].(string), "Answered: terminate requirement") {
		t.Errorf("edited text %q", e["text"])
	}
	if kb := e["reply_markup"].(map[string]any)["inline_keyboard"].([]any); len(kb) != 0 {
		t.Errorf("buttons still present: %v", kb)
	}
	if len(r.api.answered) != 1 {
		t.Errorf("callback not acknowledged")
	}
}

func TestTelegramForeignChatIgnored(t *testing.T) {
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.tap(10, ownerChat+1, "ask|"+r.askID+"|drop") // another chat
	r.api.tap(11, ownerChat, "ask|"+r.askID+"|resume")
	await(t, r.api, "second tap handled", func(f *fakeAPI) bool { return len(f.edits) == 1 })
	if got := r.answeredWith(); got != "resume" {
		t.Fatalf("answer = %q: the foreign tap must not count", got)
	}
	if len(r.api.answered) != 1 {
		t.Errorf("foreign tap was answered through the API")
	}
}

func TestTelegramDoubleTap(t *testing.T) {
	r := newRig(t)
	stop := r.run(r.notifier())
	defer stop()
	r.api.tap(10, ownerChat, "ask|"+r.askID+"|drop")
	r.api.tap(11, ownerChat, "ask|"+r.askID+"|resume")
	await(t, r.api, "both taps handled", func(f *fakeAPI) bool { return len(f.edits) == 2 })
	if got := r.answeredWith(); got != "drop" {
		t.Fatalf("answer = %q: the second tap must not change it", got)
	}
	if !strings.Contains(r.api.edits[1]["text"].(string), "Already handled") {
		t.Errorf("second edit %q", r.api.edits[1]["text"])
	}
}

func TestTelegramOffsetPersistedAcrossRestart(t *testing.T) {
	r := newRig(t)
	stop := r.run(r.notifier())
	r.api.tap(41, ownerChat, "ask|"+r.askID+"|drop")
	await(t, r.api, "tap handled", func(f *fakeAPI) bool { return len(f.edits) == 1 })
	stop()
	raw, err := os.ReadFile(r.offset)
	if err != nil || strings.TrimSpace(string(raw)) != "41" {
		t.Fatalf("offset file %q, %v", raw, err)
	}

	before := r.api.count(func(f *fakeAPI) int { return len(f.polls) })
	stop = r.run(r.notifier()) // restart: a new process reads the file
	defer stop()
	await(t, r.api, "poll after restart", func(f *fakeAPI) bool { return len(f.polls) > before })
	r.api.mu.Lock()
	first := r.api.polls[before]
	edits := len(r.api.edits)
	r.api.mu.Unlock()
	if first != 42 {
		t.Errorf("first poll after restart used offset %d, want 42", first)
	}
	if edits != 1 {
		t.Errorf("tap handled again after restart")
	}
}

func TestTelegramErrorsDoNotLeakToken(t *testing.T) {
	r := newRig(t)
	n := r.notifier()
	r.api.srv.Close()
	x, _, cerr := privguard.CheckText(ownerTextChecker(t.TempDir()), "x")
	if cerr != nil {
		t.Fatal(cerr)
	}
	err := n.SendText(context.Background(), x)
	if err == nil || strings.Contains(err.Error(), testToken) {
		t.Fatalf("error %v must exist and not contain the token", err)
	}
}
