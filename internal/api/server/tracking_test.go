package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

func TestTrackingProjectRequirementsShowAsTracking(t *testing.T) {
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC))
	st, err := sqlite.Open(ctx, t.TempDir(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	src := Source{Work: st.Work, Clock: clk, Home: t.TempDir(), Loc: time.UTC,
		Tracking: func() []string { return []string{"fore"} },
		ReqAdd: func(ctx context.Context, project, title string) (string, error) {
			id, err := state.AddTrackedRequirement(ctx, st.Work, project, title)
			return "created " + id, err
		}}
	srv := httptest.NewServer(src.Handler())
	t.Cleanup(srv.Close)
	post := func(body string) (int, string) {
		t.Helper()
		resp, err := http.Post(srv.URL+ReqAddPath, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var r Reply
		_ = json.NewDecoder(resp.Body).Decode(&r)
		return resp.StatusCode, r.Message
	}
	if code, msg := post(`{"project":"fore","title":"write the digest"}`); code != http.StatusOK || msg != "created R-fore-1" {
		t.Fatalf("req add = %d %q", code, msg)
	}
	if code, _ := post(`{"project":"fore","title":""}`); code != http.StatusConflict {
		t.Fatalf("an empty title answered %d, want 409", code)
	}
	snap, err := src.Snapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Requirements) != 1 || snap.Requirements[0].ID != "R-fore-1" || snap.Requirements[0].Phase != PhaseTracking {
		t.Fatalf("requirements = %+v, want R-fore-1 in phase tracking", snap.Requirements)
	}
	unavailable := Source{Work: st.Work, Clock: clk, Home: t.TempDir()}
	rec := httptest.NewRecorder()
	unavailable.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ReqAddPath, strings.NewReader(`{}`)))
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("a daemon without req add answered %d, want 501", rec.Code)
	}
}
