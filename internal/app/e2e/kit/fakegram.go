package kit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// FakeTelegram is a Bot API that refuses what the real one refuses (D-199):
// text over 4096 UTF-16 units, an empty text, callback_data over 64 bytes, and
// more than one message per second to the chat (429 with retry_after). The
// rate is judged on the clock the daemon runs on, so a test moves it with the
// scenario clock. Foreman sends plain text only, so a request with parse_mode
// is a violation too. Rule violations are listed by Rejected; refusals the
// test asked for (Fail, Refuse) are not.
type FakeTelegram struct {
	URL  string
	Chat int64

	clk  clock.Clock
	done chan struct{}

	mu       sync.Mutex
	sent     []TelegramMsg
	rejected []string
	faults   []tgFault
	refused  []string // text fragments answered with 400
	attempts map[string]int
	last     time.Time
	taps     []json.RawMessage // queued callback_query updates, update id = index+1
	edits    chan string       // text of each editMessageText, in order
	wake     chan struct{}     // a tap was queued
}

// TelegramMsg is one accepted message: its text and the callback_data of its
// buttons, in order.
type TelegramMsg struct {
	Text    string
	Buttons []string
}

type tgFault struct {
	code       int
	desc       string
	retryAfter int
}

// NewFakeTelegram starts the fake; its rate limit reads clk.
func NewFakeTelegram(t *testing.T, clk clock.Clock) *FakeTelegram {
	t.Helper()
	f := &FakeTelegram{Chat: 777, clk: clk, done: make(chan struct{}), attempts: map[string]int{}, edits: make(chan string, 16), wake: make(chan struct{}, 16)}
	srv := httptest.NewServer(http.HandlerFunc(f.handle))
	f.URL = srv.URL
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(f.done) }) // runs first: lets long polls return
	return f
}

// Configure points the daemon's notification at the fake: chat id, a token file
// in a private secrets directory, and the server URL.
func (f *FakeTelegram) Configure(t *testing.T, cfg *app.Config) {
	t.Helper()
	dir := t.TempDir()
	token := "123456:" + strings.Repeat("t", 40)
	if err := os.WriteFile(filepath.Join(dir, "foreman.telegram.token"), []byte(token), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg.SecretsDir, cfg.TelegramURL = dir, f.URL
	cfg.Notify = schema.Notify{ChatID: f.Chat}
}

// Fail makes the next sendMessage answer with the given error (retryAfter in
// seconds, for 429).
func (f *FakeTelegram) Fail(code int, desc string, retryAfter int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.faults = append(f.faults, tgFault{code, desc, retryAfter})
}

// Refuse answers every message containing sub with 400 "chat not found" for
// good, as Telegram does for a message it will never take.
func (f *FakeTelegram) Refuse(sub string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused = append(f.refused, sub)
}

// Sent is the accepted messages in wire order.
func (f *FakeTelegram) Sent() []TelegramMsg {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]TelegramMsg(nil), f.sent...)
}

// Rejected is every Telegram rule the daemon broke, one line each.
func (f *FakeTelegram) Rejected() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.rejected...)
}

// Attempts counts the requests (accepted or not) whose text contains sub.
func (f *FakeTelegram) Attempts(sub string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for text, c := range f.attempts {
		if strings.Contains(text, sub) {
			n += c
		}
	}
	return n
}

func (f *FakeTelegram) handle(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		f.getUpdates(w, r)
	case strings.HasSuffix(r.URL.Path, "/editMessageText"):
		_ = r.ParseMultipartForm(1 << 20)
		select {
		case f.edits <- r.FormValue("text"):
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	case strings.HasSuffix(r.URL.Path, "/sendMessage"):
		f.sendMessage(w, r)
	default:
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
	}
}

func (f *FakeTelegram) sendMessage(w http.ResponseWriter, r *http.Request) {
	in := map[string]any{}
	if r.ParseMultipartForm(1<<20) == nil {
		for k, v := range r.MultipartForm.Value {
			var parsed any
			if json.Unmarshal([]byte(v[0]), &parsed) == nil {
				in[k] = parsed
			} else {
				in[k] = v[0]
			}
		}
	}
	text, _ := in["text"].(string)
	code, desc, retry := f.judge(in, text)
	if code != 0 {
		body := map[string]any{"ok": false, "error_code": code, "description": desc}
		if retry > 0 {
			body["parameters"] = map[string]any{"retry_after": retry}
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
		return
	}
	f.mu.Lock()
	f.sent = append(f.sent, TelegramMsg{Text: text, Buttons: buttons(in)})
	n := len(f.sent)
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{
		"message_id": 100 + n, "date": 1, "chat": map[string]any{"id": f.Chat, "type": "private"}}})
}

// judge decides one request; a broken rule is also recorded for Rejected.
func (f *FakeTelegram) judge(in map[string]any, text string) (code int, desc string, retry int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts[text]++
	now := f.clk.Now()
	tooFast := !f.last.IsZero() && now.Sub(f.last) < time.Second
	if !tooFast {
		f.last = now
	}
	switch {
	case len(f.faults) > 0:
		x := f.faults[0]
		f.faults = f.faults[1:]
		return x.code, x.desc, x.retryAfter
	case f.refusedText(text):
		return http.StatusBadRequest, "Bad Request: chat not found", 0
	case tooFast:
		code, desc, retry = http.StatusTooManyRequests, "Too Many Requests: retry after 1", 1
	default:
		if d := contentRule(in, text); d != "" {
			code, desc = http.StatusBadRequest, d
		}
	}
	if code != 0 {
		f.rejected = append(f.rejected, desc)
	}
	return code, desc, retry
}

func (f *FakeTelegram) refusedText(text string) bool {
	for _, sub := range f.refused {
		if strings.Contains(text, sub) {
			return true
		}
	}
	return false
}

// contentRule is the Bot API's complaint about the text, parse mode and
// buttons of a message, or "" when it would accept them.
func contentRule(in map[string]any, text string) string {
	switch {
	case strings.TrimSpace(text) == "":
		return "Bad Request: message text is empty"
	case len(utf16.Encode([]rune(text))) > 4096:
		return "Bad Request: message is too long"
	case in["parse_mode"] != nil:
		return "Bad Request: foreman sends plain text only (D-199)"
	}
	for _, d := range buttons(in) {
		if len(d) > 64 {
			return "Bad Request: BUTTON_DATA_INVALID"
		}
	}
	return ""
}

func buttons(in map[string]any) []string {
	var out []string
	kb, _ := in["reply_markup"].(map[string]any)
	rows, _ := kb["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			d, _ := b.(map[string]any)["callback_data"].(string)
			out = append(out, d)
		}
	}
	return out
}

// Tap queues the owner pressing the button with callback_data data on a
// message that shows text; the daemon's poller picks it up.
func (f *FakeTelegram) Tap(data, text string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := len(f.taps) + 1
	u, _ := json.Marshal(map[string]any{"update_id": id, "callback_query": map[string]any{
		"id": "cb", "from": map[string]any{"id": f.Chat, "is_bot": false, "first_name": "o"}, "data": data,
		"message": map[string]any{"message_id": 101, "date": 1, "chat": map[string]any{"id": f.Chat, "type": "private"}, "text": text}}})
	f.taps = append(f.taps, u)
	f.wake <- struct{}{}
}

// NextEdit waits for the next editMessageText and returns its text.
func (f *FakeTelegram) NextEdit(t *testing.T) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second) // hang-guard
	defer cancel()
	select {
	case s := <-f.edits:
		return s
	case <-ctx.Done():
		t.Fatal("no editMessageText arrived")
		return ""
	}
}

// getUpdates is a long poll: it answers with the queued taps at or after the
// offset, or waits until the client goes away or the fake shuts down. A poll
// that finds nothing wakes again whenever the test queues a tap.
func (f *FakeTelegram) getUpdates(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseMultipartForm(1 << 20)
	off, _ := strconv.Atoi(r.FormValue("offset"))
	for {
		f.mu.Lock()
		var out []json.RawMessage
		for i, u := range f.taps {
			if i+1 >= off {
				out = append(out, u)
			}
		}
		f.mu.Unlock()
		if len(out) > 0 {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-f.done:
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": []any{}})
			return
		case <-f.wake:
		}
	}
}
