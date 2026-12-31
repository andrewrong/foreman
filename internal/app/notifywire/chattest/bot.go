// Package chattest is what the tests of the owner chat wiring share with the
// daemon tests of internal/app: a fake Telegram Bot API and the requirements
// and asks the notify paths are driven with. Only tests import it.
package chattest

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	// Token and Chat are the bot token and the owner's chat of the fake server.
	Token = "123456:test-token-that-must-never-be-logged"
	Chat  = int64(777)
	// Wait is the hang-guard bound of every wait on the server; it never elapses
	// in a passing run.
	Wait = 30 * time.Second
)

// Bot is a fake Telegram Bot API: the library's server URL points at it.
type Bot struct {
	srv *httptest.Server

	mu       sync.Mutex
	updates  []json.RawMessage // queued, delivered once the offset allows
	ids      []int64
	polls    []int64 // offset of every getUpdates request
	sent     []map[string]any
	edits    []map[string]any
	answered []map[string]any
	wake     chan struct{}
}

// URL is the server URL the Telegram library is pointed at.
func (f *Bot) URL() string { return f.srv.URL }

// Close stops the server: calls made afterwards fail.
func (f *Bot) Close() { f.srv.Close() }

// NewBot starts a fake server, closed with the test.
func NewBot(t *testing.T) *Bot {
	f := &Bot{wake: make(chan struct{}, 100)}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *Bot) handle(w http.ResponseWriter, r *http.Request) {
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
	if !strings.Contains(r.URL.Path, "/bot"+Token+"/") {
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
		f.mu.Lock()
		f.sent = append(f.sent, in)
		f.mu.Unlock()
		reply(map[string]any{"message_id": 100 + len(f.sent), "date": 1, "chat": map[string]any{"id": Chat, "type": "private"}})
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

// Tap queues a callback_query update from chat for ask option.
func (f *Bot) Tap(updateID, chat int64, data string) { f.TapFrom(updateID, chat, chat, data) }

// TapFrom is Tap by user from in chat, as in a group.
func (f *Bot) TapFrom(updateID, chat, from int64, data string) {
	u, _ := json.Marshal(map[string]any{
		"update_id": updateID,
		"callback_query": map[string]any{
			"id": "cb" + strconv.FormatInt(updateID, 10), "from": map[string]any{"id": from, "is_bot": false, "first_name": "o"},
			"data":    data,
			"message": map[string]any{"message_id": 101, "date": 1, "chat": map[string]any{"id": chat, "type": "private"}, "text": "old"},
		},
	})
	f.mu.Lock()
	f.updates, f.ids = append(f.updates, u), append(f.ids, updateID)
	f.mu.Unlock()
	f.wake <- struct{}{}
}

// Sent, Edits, Answered and Polls are what the daemon has asked of the
// server so far.
func (f *Bot) Sent() []map[string]any     { return snapshot(f, &f.sent) }
func (f *Bot) Edits() []map[string]any    { return snapshot(f, &f.edits) }
func (f *Bot) Answered() []map[string]any { return snapshot(f, &f.answered) }
func (f *Bot) Polls() []int64             { return snapshot(f, &f.polls) }

func snapshot[T any](f *Bot, s *[]T) []T {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(*s)
}

// Await polls cond, but only through ctx: no sleeping, hard deadline.
func (f *Bot) Await(t *testing.T, what string, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), Wait) // hang-guard
	defer cancel()
	for !cond() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		default:
			runtime.Gosched()
		}
	}
}

// Say queues a text message update from chat.
func (f *Bot) Say(updateID, chat int64, text string) {
	u, _ := json.Marshal(map[string]any{"update_id": updateID, "message": map[string]any{
		"message_id": updateID, "date": 1, "from": map[string]any{"id": chat, "is_bot": false, "first_name": "o"},
		"chat": map[string]any{"id": chat, "type": "private"}, "text": text}})
	f.mu.Lock()
	f.updates, f.ids = append(f.updates, u), append(f.ids, updateID)
	f.mu.Unlock()
	f.wake <- struct{}{}
}

// Texts are the messages the daemon sent to the owner, in order.
func (f *Bot) Texts() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, m := range f.sent {
		s, _ := m["text"].(string)
		out = append(out, s)
	}
	return out
}

// Buttons are the "label=callback data" of the keyboard of sent message i,
// EditButtons those of edit i.
func (f *Bot) Buttons(i int) []string     { return buttons(f.Sent()[i]) }
func (f *Bot) EditButtons(i int) []string { return buttons(f.Edits()[i]) }

func buttons(msg map[string]any) (out []string) {
	mk, _ := msg["reply_markup"].(map[string]any)
	rows, _ := mk["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			out = append(out, fmt.Sprintf("%s=%s", b.(map[string]any)["text"], b.(map[string]any)["callback_data"]))
		}
	}
	return out
}

// EditText is the text of edit i of the fake server.
func (f *Bot) EditText(i int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, _ := f.edits[i]["text"].(string)
	return s
}
