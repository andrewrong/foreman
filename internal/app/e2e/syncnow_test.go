package e2e

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// syncRig is the real composed app with the daemon's sync-now route in front
// of it, a fake clock and a fake GitHub (D-506).
type syncRig struct {
	t     *testing.T
	a     *app.App
	cfg   app.Config
	clk   *clock.Fake
	gh    *mirrorHub
	src   server.Source
	first string
}

func newSyncRig(t *testing.T) *syncRig {
	t.Helper()
	ctx := context.Background()
	f := kit.NewFixture(t)
	clk := clock.NewFake(time.Unix(1_800_000_000, 0).UTC())
	fake, _ := kit.NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	gh := newMirrorHub(t, fake)
	cfg := f.Config(clk, gh.srv.URL, func(string, state.Event, state.Outcome) {})
	a, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	r := &syncRig{t: t, a: a, cfg: cfg, clk: clk, gh: gh}
	r.src = server.Source{Work: a.Stores.Work, Clock: clk, Home: cfg.Home, Loc: time.UTC,
		SyncNow: func(c context.Context, source string) server.SyncNowReply { return a.SyncNow(c, clk, source) }}
	r.tick() // the first pass, at t0
	r.first = r.stamp()
	return r
}

func (r *syncRig) tick() {
	r.a.StartGHMirror(context.Background(), r.cfg)
	r.a.WaitBackground()
}

func (r *syncRig) stamp() string { return r.clk.Now().UTC().Format(time.RFC3339) }

func (r *syncRig) graphql(want int, what string) {
	r.t.Helper()
	if g, _ := r.gh.calls(); g != want {
		r.t.Fatalf("graphql calls %s = %d, want %d", what, g, want)
	}
}

func (r *syncRig) syncNow() (int, server.SyncNowReply) {
	r.t.Helper()
	rec := httptest.NewRecorder()
	r.src.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, server.SyncNowPath, strings.NewReader(`{"source":"web"}`)))
	var rep server.SyncNowReply
	if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
		r.t.Fatalf("%v: %s", err, rec.Body)
	}
	return rec.Code, rep
}

func (r *syncRig) syncedAt() (string, string) {
	r.t.Helper()
	rec := httptest.NewRecorder()
	r.src.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, server.PRsPath, nil))
	var got server.PRs
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || len(got.Projects) != 1 || len(got.Projects[0].PRs) != 1 {
		r.t.Fatalf("prs: %v %s", err, rec.Body)
	}
	return got.Projects[0].LastSyncedAt, got.Projects[0].PRs[0].CI
}

func (r *syncRig) mustAllow(at string) {
	r.t.Helper()
	if code, rep := r.syncNow(); code != http.StatusOK || !rep.Allowed {
		r.t.Fatalf("sync-now %s: %d %+v", at, code, rep)
	}
}

// test:sync-now-triggers-mirror (D-506): a call inside the 5 minute mirror
// interval makes the next tick read GitHub at once, the PR page's sync time and
// CI move, and the force is spent after one pass.
func TestSyncNowTriggersMirror(t *testing.T) {
	t.Parallel()
	r := newSyncRig(t)
	r.gh.setCI("SUCCESS")
	r.clk.Advance(30 * time.Second) // inside the mirror's own interval
	r.tick()
	r.graphql(1, "inside the interval")

	r.mustAllow("first")
	r.tick()
	r.graphql(2, "after sync-now")
	if at, ci := r.syncedAt(); at != r.stamp() || at == r.first || ci != "success" {
		t.Fatalf("mirror: synced %q (was %q, now %q) ci %q", at, r.first, r.stamp(), ci)
	}
	r.tick() // the force is spent: the next tick is quiet again
	r.graphql(2, "on the next tick")
}

// test:sync-now-rate-limit (D-506): a second call inside 60 seconds is refused
// with the wait and reads nothing; it is allowed again at 60 seconds.
func TestSyncNowRateLimit(t *testing.T) {
	t.Parallel()
	r := newSyncRig(t)
	r.mustAllow("first")
	r.tick()
	r.graphql(2, "after sync-now")

	if code, rep := r.syncNow(); code != http.StatusTooManyRequests || rep.Allowed || rep.RetryAfterSeconds != 60 || rep.Reason == "" {
		t.Fatalf("second call at once: %d %+v", code, rep)
	}
	r.clk.Advance(59 * time.Second)
	if code, rep := r.syncNow(); code != http.StatusTooManyRequests || rep.RetryAfterSeconds != 1 {
		t.Fatalf("at 59s: %d %+v", code, rep)
	}
	r.tick()
	r.graphql(2, "after refused calls")
	r.clk.Advance(time.Second)
	r.mustAllow("at 60s")
	r.tick()
	r.graphql(3, "after the allowed call")
}

// test:sync-now-audited (D-506): every call, allowed or refused, is a web_audit
// row with its op, source and result.
func TestSyncNowAudited(t *testing.T) {
	t.Parallel()
	r := newSyncRig(t)
	r.mustAllow("first")
	r.syncNow()
	r.syncNow()
	r.clk.Advance(time.Minute)
	r.mustAllow("after a minute")

	type row struct{ op, source, result string }
	var got []row
	err := r.a.Stores.Work.Read(context.Background(), func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT op, source, result FROM web_audit ORDER BY id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var x row
			if err := rows.Scan(&x.op, &x.source, &x.result); err != nil {
				return err
			}
			got = append(got, x)
		}
		return rows.Err()
	})
	want := []row{{"sync_now", "web", "allowed"}, {"sync_now", "web", "refused"}, {"sync_now", "web", "refused"}, {"sync_now", "web", "allowed"}}
	if err != nil || len(got) != len(want) {
		t.Fatalf("audit rows %v (%v), want %v", got, err, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("audit rows %v, want %v", got, want)
		}
	}
}
