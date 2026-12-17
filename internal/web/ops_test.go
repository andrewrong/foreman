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
