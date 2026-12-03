package telegram

// Tests of the sender boundary (D-199): the real Notifier and the real
// go-telegram/bot library talk to a strict fake Bot API that enforces
// Telegram's own limits. A violation shows up as a refused request.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/privguard"
)

const (
	testToken = "123456:test-token-that-must-never-be-logged"
	testChat  = int64(777)
	testWait  = 30 * time.Second // hang-guard bound; never elapses in a passing run
)

// fault is an injected sendMessage failure.
type fault struct {
	code       int
	desc       string
	retryAfter int
}

// strictAPI is a fake Bot API that refuses what the real one refuses.
type strictAPI struct {
	srv *httptest.Server
	clk clock.Clock

	mu       sync.Mutex
	sent     []map[string]any
	rejected []string
	faults   []fault // consumed one per sendMessage
	times    []time.Time
	lastSend time.Time
	// latency is how long each request takes to arrive, consumed one per
	// sendMessage: the fake clock moves by it before the request is judged.
	latency []time.Duration
}

func newStrictAPI(t *testing.T, clk clock.Clock) *strictAPI {
	f := &strictAPI{clk: clk}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *strictAPI) handle(w http.ResponseWriter, r *http.Request) {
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
	if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		return
	}
	code, desc, retry := f.judge(in)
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
	f.sent = append(f.sent, in)
	n := len(f.sent)
	f.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{
		"message_id": 100 + n, "date": 1, "chat": map[string]any{"id": testChat, "type": "private"}}})
}

// judge decides one sendMessage: an injected fault, the rate limit, or the
// content rules. Code 0 means accepted. A refusal is recorded.
func (f *strictAPI) judge(in map[string]any) (code int, desc string, retry int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.latency) > 0 {
		if fake, ok := f.clk.(*clock.Fake); ok {
			fake.Advance(f.latency[0])
		}
		f.latency = f.latency[1:]
	}
	now := f.clk.Now()
	f.times = append(f.times, now)
	tooFast := !f.lastSend.IsZero() && now.Sub(f.lastSend) < time.Second
	if !tooFast {
		f.lastSend = now
	}
	switch {
	case len(f.faults) > 0:
		x := f.faults[0]
		f.faults = f.faults[1:]
		code, desc, retry = x.code, x.desc, x.retryAfter
	case tooFast:
		code, desc, retry = http.StatusTooManyRequests, "Too Many Requests: retry after 1", 1
	default:
		if d := checkContent(in); d != "" {
			code, desc = http.StatusBadRequest, d
		}
	}
	if code != 0 {
		f.rejected = append(f.rejected, desc)
	}
	return code, desc, retry
}

// checkContent returns the Bot API's complaint about the text, entities and
// buttons of a message, or "" when it would accept them.
func checkContent(in map[string]any) string {
	text, _ := in["text"].(string)
	switch {
	case strings.TrimSpace(text) == "":
		return "Bad Request: message text is empty"
	case units(text) > 4096:
		return "Bad Request: message is too long"
	}
	kb, _ := in["reply_markup"].(map[string]any)
	rows, _ := kb["inline_keyboard"].([]any)
	for _, row := range rows {
		for _, b := range row.([]any) {
			if d, _ := b.(map[string]any)["callback_data"].(string); len(d) > 64 {
				return "Bad Request: BUTTON_DATA_INVALID"
			}
		}
	}
	return ""
}

type boundary struct {
	t    *testing.T
	api  *strictAPI
	clk  *clock.Fake
	tg   *Notifier
	logs []string
}

// newBoundary builds a Notifier with real pacing on a fake clock; the fake
// API judges the rate on the same clock.
func newBoundary(t *testing.T) *boundary {
	t.Helper()
	b := &boundary{t: t, clk: clock.NewFake(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC))}
	b.api = newStrictAPI(t, b.clk)
	tg, err := New(Config{Token: testToken, ChatID: testChat, ServerURL: b.api.srv.URL,
		Check: privguard.SecretsChecker{}, Clock: b.clk, Logf: func(f string, a ...any) { b.logs = append(b.logs, f) }})
	if err != nil {
		t.Fatal(err)
	}
	b.tg = tg
	return b
}

// drive runs fn while moving the fake clock forward until it returns, so
// every pacing, back-off and retry_after wait ends without real waiting.
func (b *boundary) drive(fn func() error) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	ctx, cancel := context.WithTimeout(context.Background(), testWait) // hang-guard
	defer cancel()
	for {
		select {
		case err := <-done:
			return err
		case <-ctx.Done():
			b.t.Fatal("send did not finish")
		default:
			b.clk.Advance(500 * time.Millisecond)
			runtime.Gosched()
		}
	}
}

func (b *boundary) text(s string) privguard.Checked {
	c, _, err := privguard.CheckText(privguard.SecretsChecker{}, s)
	if err != nil {
		b.t.Fatal(err)
	}
	return c
}

func (b *boundary) sendText(s string) error {
	return b.drive(func() error { return b.tg.SendText(context.Background(), b.text(s)) })
}

func (b *boundary) texts() []string {
	b.api.mu.Lock()
	defer b.api.mu.Unlock()
	var out []string
	for _, m := range b.api.sent {
		out = append(out, m["text"].(string))
	}
	return out
}

func (b *boundary) noRejects() {
	b.t.Helper()
	b.api.mu.Lock()
	defer b.api.mu.Unlock()
	if len(b.api.rejected) != 0 {
		b.t.Errorf("the strict fake refused requests: %v", b.api.rejected)
	}
}

func TestTelegramLongMessageSplits(t *testing.T) {
	line := strings.Repeat("x", 99) + "\n"
	cases := []struct {
		name      string
		text      string
		wantParts int
	}{
		{"fits", strings.Repeat("a", 4096), 1},
		{"lines", strings.Repeat(line, 100), 3}, // 10000 chars
		{"one huge line", strings.Repeat("y", 9000), 3},
		{"surrogate pairs count twice", strings.Repeat("😀", 3000), 2}, // 6000 UTF-16 units
		{"cjk lines", strings.Repeat(strings.Repeat("字", 49)+"\n", 120), 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBoundary(t)
			if err := b.sendText(c.text); err != nil {
				t.Fatal(err)
			}
			b.noRejects()
			got := b.texts()
			if len(got) != c.wantParts {
				t.Fatalf("%d messages, want %d", len(got), c.wantParts)
			}
			var body strings.Builder
			for i, m := range got {
				if c.wantParts > 1 {
					head := "（" + string(rune('1'+i)) + "/" + string(rune('0'+c.wantParts)) + "）\n"
					if !strings.HasPrefix(m, head) {
						t.Errorf("part %d lacks header %q", i+1, head)
					}
					m = strings.TrimPrefix(m, head)
				}
				body.WriteString(m)
			}
			if strings.ReplaceAll(body.String(), "\n", "") != strings.ReplaceAll(c.text, "\n", "") {
				t.Errorf("the parts do not add up to the text")
			}
		})
	}
}

func TestTelegramPartsAreCapped(t *testing.T) {
	b := newBoundary(t)
	if err := b.sendText(strings.Repeat(strings.Repeat("z", 99)+"\n", 600)); err != nil { // 60000 chars
		t.Fatal(err)
	}
	b.noRejects()
	got := b.texts()
	if len(got) != 4 {
		t.Fatalf("%d messages, want the cap of 4", len(got))
	}
	if !strings.HasSuffix(got[3], "…已截断，完整内容：foreman status") || strings.Contains(got[2], "已截断") {
		t.Errorf("only the last part says it was cut: %q", got[3][len(got[3])-60:])
	}
}

func TestTelegramCallbackDataLimit(t *testing.T) {
	b := newBoundary(t)
	a := ask.Ask{ID: strings.Repeat("i", 70), Options: []ask.Option{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}}
	err := b.drive(func() error {
		return b.tg.SendAsk(context.Background(), a, b.text("t"), []privguard.Checked{b.text("A"), b.text("B")})
	})
	if !errors.Is(err, ask.ErrPermanent) {
		t.Fatalf("err = %v, want a permanent failure", err)
	}
	if n := len(b.texts()) + len(b.api.rejected); n != 0 {
		t.Errorf("%d requests reached the API for buttons it would refuse", n)
	}
}

// A retry that is told parts 1 and 2 were delivered sends part 3 only, and
// each accepted part is reported so the queue can remember it.
func TestTelegramResumesAfterDeliveredParts(t *testing.T) {
	b := newBoundary(t)
	var done []int
	ctx := ask.WithProgress(context.Background(), 2, func(n int) { done = append(done, n) })
	text := strings.Repeat(strings.Repeat("x", 99)+"\n", 100) // three parts
	if err := b.drive(func() error { return b.tg.SendText(ctx, b.text(text)) }); err != nil {
		t.Fatal(err)
	}
	got := b.texts()
	if len(got) != 1 || !strings.HasPrefix(got[0], "（3/3）\n") {
		t.Fatalf("want only part 3 on the wire, got %d messages", len(got))
	}
	if len(done) != 1 || done[0] != 3 {
		t.Errorf("reported parts = %v, want [3]", done)
	}
}

func TestTelegramFailureSemantics(t *testing.T) {
	cases := []struct {
		name         string
		faults       []fault
		wantErr      string // "", "transient", "permanent"
		wantRequests int
		minGap       time.Duration // between the first two requests
	}{
		{"429 honours retry_after", []fault{{429, "Too Many Requests: retry after 7", 7}}, "", 2, 7 * time.Second},
		{"429 beyond the bound is left to the next tick", []fault{{429, "Too Many Requests: retry after 3600", 3600}}, "transient", 1, 0},
		{"502 is retried with back-off", []fault{{502, "Bad Gateway", 0}, {502, "Bad Gateway", 0}}, "", 3, time.Second},
		{"5xx forever stops after 4 requests", []fault{{500, "x", 0}, {500, "x", 0}, {500, "x", 0}, {500, "x", 0}, {500, "x", 0}}, "transient", 4, time.Second},
		{"403 bot blocked is permanent", []fault{{403, "Forbidden: bot was blocked by the user", 0}}, "permanent", 1, 0},
		{"400 chat not found is permanent", []fault{{400, "Bad Request: chat not found", 0}}, "permanent", 1, 0},
		{"401 is permanent", []fault{{401, "Unauthorized", 0}}, "permanent", 1, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b := newBoundary(t)
			b.api.faults = c.faults
			err := b.sendText("hello")
			switch {
			case c.wantErr == "" && err != nil:
				t.Fatalf("err = %v", err)
			case c.wantErr == "permanent" && !errors.Is(err, ask.ErrPermanent):
				t.Fatalf("err = %v, want permanent", err)
			case c.wantErr == "transient" && (err == nil || errors.Is(err, ask.ErrPermanent)):
				t.Fatalf("err = %v, want a transient error", err)
			}
			b.api.mu.Lock()
			defer b.api.mu.Unlock()
			if len(b.api.times) != c.wantRequests {
				t.Fatalf("%d requests, want %d", len(b.api.times), c.wantRequests)
			}
			if c.minGap > 0 {
				if gap := b.api.times[1].Sub(b.api.times[0]); gap < c.minGap {
					t.Errorf("retry came after %v, want at least %v", gap, c.minGap)
				}
			}
			if strings.Contains(strings.Join(b.logs, ""), testToken) {
				t.Errorf("token in the log")
			}
		})
	}
}

func TestTelegramPermanentFailureIsLoggedOnce(t *testing.T) {
	b := newBoundary(t)
	b.api.faults = []fault{{403, "Forbidden: bot was blocked by the user", 0}, {403, "Forbidden: bot was blocked by the user", 0}}
	for i := 0; i < 2; i++ {
		if err := b.sendText("hello"); !errors.Is(err, ask.ErrPermanent) {
			t.Fatalf("send %d: %v", i, err)
		}
	}
	if len(b.logs) != 1 {
		t.Errorf("logged %d times, want once: %v", len(b.logs), b.logs)
	}
}

func TestTelegramSendsArePaced(t *testing.T) {
	b := newBoundary(t)
	// Three parts and a second message right behind them: the fake answers 429
	// to anything faster than 1/s, so a missing pacing would show as retries.
	if err := b.sendText(strings.Repeat(strings.Repeat("p", 99)+"\n", 100)); err != nil {
		t.Fatal(err)
	}
	if err := b.sendText("next"); err != nil {
		t.Fatal(err)
	}
	b.api.mu.Lock()
	defer b.api.mu.Unlock()
	if len(b.api.times) != 4 {
		t.Fatalf("%d requests for 4 messages: %v", len(b.api.times), b.api.rejected)
	}
	for i := 1; i < len(b.api.times); i++ {
		if gap := b.api.times[i].Sub(b.api.times[i-1]); gap < time.Second {
			t.Errorf("messages %d and %d only %v apart", i, i+1, gap)
		}
	}
}

// The interval counts from the answer: a request that took long to arrive must
// not let the next one arrive less than a second after it (Telegram counts
// arrival times, not the moments the sender started).
func TestTelegramPacingFollowsArrivalNotStart(t *testing.T) {
	b := newBoundary(t)
	b.api.latency = []time.Duration{900 * time.Millisecond}
	// The first send needs no pacing and so no clock help; the second waits on a
	// timer, which the clock is moved to exactly (AdvanceToNext), never past.
	if err := b.tg.SendText(context.Background(), b.text("first")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.tg.SendText(context.Background(), b.text("second")) }()
	ctx, cancel := context.WithTimeout(context.Background(), testWait) // hang-guard
	defer cancel()
	for waiting := true; waiting; {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			waiting = false
		case <-ctx.Done():
			t.Fatal("send did not finish")
		default:
			b.clk.AdvanceToNext(2 * time.Second)
			runtime.Gosched()
		}
	}
	b.api.mu.Lock()
	defer b.api.mu.Unlock()
	if len(b.api.times) != 2 || len(b.api.rejected) != 0 {
		t.Fatalf("%d requests for 2 messages, refused: %v", len(b.api.times), b.api.rejected)
	}
}

func TestStrictFakeRefusesTelegramViolations(t *testing.T) {
	huge := strings.Repeat("z", 65)
	button := map[string]any{"inline_keyboard": []any{[]any{map[string]any{"text": "b", "callback_data": huge}}}}
	cases := []struct {
		name string
		in   map[string]any
		want string
	}{
		{"too long in UTF-16 units", map[string]any{"text": strings.Repeat("😀", 2049)}, "message is too long"},
		{"empty", map[string]any{"text": " \n"}, "text is empty"},
		{"callback data", map[string]any{"text": "x", "reply_markup": button}, "BUTTON_DATA_INVALID"},
		{"fine", map[string]any{"text": strings.Repeat("a", 4096)}, ""},
	}
	for _, c := range cases {
		if got := checkContent(c.in); (c.want == "" && got != "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// A burst gets 429 with retry_after, as the real API does.
	f := newStrictAPI(t, clock.NewFake(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)))
	f.judge(map[string]any{"text": "a"})
	if code, _, retry := f.judge(map[string]any{"text": "b"}); code != http.StatusTooManyRequests || retry != 1 {
		t.Errorf("burst: code %d retry_after %d, want 429 and 1", code, retry)
	}
}
