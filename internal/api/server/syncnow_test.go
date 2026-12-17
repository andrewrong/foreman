package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// test:sync-now-route (D-506): the daemon's sync-now operation answers 200 when
// it was accepted and 429 with the wait when the rate limit refused it; the
// caller's source reaches the hook; a daemon without the hook answers 501.
func TestSyncNowRoute(t *testing.T) {
	var gotSource string
	reply := SyncNowReply{Allowed: true, Message: "started"}
	src := Source{SyncNow: func(_ context.Context, source string) SyncNowReply {
		gotSource = source
		return reply
	}}
	post := func(s Source, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, SyncNowPath, strings.NewReader(body)))
		return rec
	}

	rec := post(src, `{"source":"web"}`)
	var got SyncNowReply
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK || !got.Allowed || got.Message != "started" || gotSource != "web" {
		t.Fatalf("allowed: code %d body %s source %q (%v)", rec.Code, rec.Body, gotSource, err)
	}

	reply = SyncNowReply{Reason: "too soon", RetryAfterSeconds: 42}
	rec = post(src, `{"source":"web"}`)
	got = SyncNowReply{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusTooManyRequests || got.Allowed || got.RetryAfterSeconds != 42 || got.Reason != "too soon" {
		t.Fatalf("refused: code %d body %s (%v)", rec.Code, rec.Body, err)
	}

	if rec = post(Source{}, `{}`); rec.Code != http.StatusNotImplemented {
		t.Fatalf("unwired: code %d, want 501", rec.Code)
	}
}
