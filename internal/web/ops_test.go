package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const syncNowPath = "/api/v1/ops/sync-now"

// postOp sends a POST that passes every guard, with a body the page should not
// be able to use to choose anything.
func (e *env) postOp(path, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "http://"+host+path, strings.NewReader(body))
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("Origin", "https://"+host)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(ActionHeader, "1")
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, r)
	return w
}

// test:web-sync-now-operation (D-506): the one allowlisted POST reaches the
// daemon with source=web whatever the page sent; a daemon refusal comes back
// as 429 with its reason and wait; only allowlisted paths and guarded POSTs get
// through; a down daemon is an error, not a success.
func TestWebSyncNowOperation(t *testing.T) {
	e := newEnv(t, true, `{}`)
	w := e.postOp(syncNowPath, `{"source":"cron"}`)
	env := decode(t, w)
	if w.Code != http.StatusOK || !env.Daemon.Up || env.Error != "" || !strings.Contains(string(env.Data), `"allowed":true`) {
		t.Fatalf("allowed: %d %s", w.Code, w.Body)
	}
	if len(e.synced) != 1 || e.synced[0] != `{"source":"web"}` {
		t.Fatalf("daemon got %q, want the web source only", e.synced)
	}

	e.syncAns = http.StatusTooManyRequests
	w = e.postOp(syncNowPath, ``)
	env = decode(t, w)
	if w.Code != http.StatusTooManyRequests || !strings.Contains(string(env.Data), `"retry_after_seconds":42`) || !strings.Contains(string(env.Data), "too soon") {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}

	if w = e.postOp("/api/v1/ops/other", `{}`); w.Code != http.StatusNotFound {
		t.Fatalf("an unlisted operation: %d, want 404", w.Code)
	}
	if got := e.do("POST", syncNowPath).Code; got != http.StatusForbidden {
		t.Fatalf("unguarded POST: %d, want 403", got)
	}
	if got := e.do("GET", syncNowPath).Code; got != http.StatusNotFound {
		t.Fatalf("GET of an operation: %d, want 404", got)
	}
	if len(e.synced) != 2 {
		t.Fatalf("daemon calls = %d, want 2", len(e.synced))
	}

	down := newEnv(t, false, ``)
	w = down.postOp(syncNowPath, `{}`)
	if env = decode(t, w); w.Code != http.StatusServiceUnavailable || env.Daemon.Up {
		t.Fatalf("daemon down: %d %s", w.Code, w.Body)
	}
}

// test:web-write-operations (D-507): answer, cancel and resume reach the daemon
// as a fixed-shape body with source=web: the fields the page may choose are
// validated and re-encoded, unknown fields are dropped, a malformed id or a body
// that is not JSON never reaches the daemon; a daemon refusal (409) comes back
// with its Chinese reason; the same guards as sync-now apply.
func TestWebWriteOperations(t *testing.T) {
	e := newEnv(t, true, `{}`)
	cases := []struct{ op, in, want string }{
		{"answer", `{"ask":"Q-a-1","option":"raise","reason":"worth it","source":"cron","evil":1}`, `answer {"ask":"Q-a-1","option":"raise","reason":"worth it","source":"web"}`},
		{"cancel", `{"req":"R-a-1","confirm":true,"x":"y"}`, `cancel {"confirm":true,"req":"R-a-1","source":"web"}`},
		{"cancel", `{"req":"R-a-2"}`, `cancel {"req":"R-a-2","source":"web"}`},
		{"resume", `{"req":"R-a-1","reason":"retry"}`, `resume {"reason":"retry","req":"R-a-1","source":"web"}`},
	}
	for i, c := range cases {
		w := e.postOp("/api/v1/ops/"+c.op, c.in)
		env := decode(t, w)
		if w.Code != http.StatusOK || !env.Daemon.Up || !strings.Contains(string(env.Data), `"ok":true`) {
			t.Fatalf("%s: %d %s", c.op, w.Code, w.Body)
		}
		if len(e.opsGot) != i+1 || e.opsGot[i] != c.want {
			t.Fatalf("daemon got %q, want %q", e.opsGot, c.want)
		}
	}
	n := len(e.opsGot)
	for _, bad := range []struct{ path, body string }{
		{"/api/v1/ops/answer", `not json`},
		{"/api/v1/ops/answer", `{"ask":"Q-a-1; rm","option":"raise"}`},
		{"/api/v1/ops/answer", `{"ask":"Q-a-1","option":"a b"}`},
		{"/api/v1/ops/cancel", `{"req":"../x","confirm":true}`},
		{"/api/v1/ops/resume", `{"req":"R-a-1","reason":"` + strings.Repeat("x", 2001) + `"}`},
	} {
		w := e.postOp(bad.path, bad.body)
		if env := decode(t, w); w.Code != http.StatusBadRequest || env.Error == "" {
			t.Errorf("%s %s: %d %s, want 400 with a reason", bad.path, bad.body, w.Code, w.Body)
		}
	}
	if len(e.opsGot) != n {
		t.Fatalf("a rejected body reached the daemon: %q", e.opsGot[n:])
	}

	e.opRefus = true
	w := e.postOp("/api/v1/ops/resume", `{"req":"R-a-1"}`)
	if env := decode(t, w); w.Code != http.StatusConflict || !strings.Contains(string(env.Data), "现在不能 continue") {
		t.Fatalf("refused: %d %s", w.Code, w.Body)
	}
	for _, op := range []string{"answer", "cancel", "resume"} {
		if got := e.do("POST", "/api/v1/ops/"+op).Code; got != http.StatusForbidden {
			t.Errorf("unguarded %s: %d, want 403", op, got)
		}
		if got := e.do("GET", "/api/v1/ops/"+op).Code; got != http.StatusNotFound {
			t.Errorf("GET %s: %d, want 404", op, got)
		}
	}
	if len(e.opsGot) != n+1 {
		t.Fatalf("guards let a call through: %q", e.opsGot[n+1:])
	}

	// D-507: the audit list is a GET passthrough, read-only.
	e.audit = `{"rows":[{"ts":"2026-12-02T09:00:00Z","op":"cancel","target":"R-a-1","source":"web","result":"allowed"}]}`
	w = e.do("GET", "/api/v1/web-audit")
	if env := decode(t, w); w.Code != http.StatusOK || !strings.Contains(string(env.Data), `"target":"R-a-1"`) {
		t.Fatalf("audit: %d %s", w.Code, w.Body)
	}
	if got := e.postOp("/api/v1/web-audit", `{}`).Code; got != http.StatusNotFound {
		t.Errorf("POST of the audit list: %d, want 404", got)
	}
}
