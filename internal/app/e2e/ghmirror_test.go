package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/mirror"
	"github.com/andrewrong/foreman/internal/pipeline/state"
)

// mirrorHub answers the mirror's two reads (change detector and GraphQL),
// counts them, and hands everything else to the shared fake GitHub.
type mirrorHub struct {
	mu      sync.Mutex
	graphql int
	rest    int
	ci      string
	srv     *httptest.Server
}

func newMirrorHub(t *testing.T, rest http.Handler) *mirrorHub {
	t.Helper()
	h := &mirrorHub{ci: "PENDING"}
	h.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.mu.Lock()
		defer h.mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/graphql":
			h.graphql++
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":{"repository":{"open":{"nodes":[` + h.node() + `]},"recent":{"nodes":[` + h.node() + `]}},
 "rateLimit":{"cost":1,"remaining":4990,"limit":5000,"resetAt":"2027-01-15T09:00:00Z"}}}`))
		case r.Method == http.MethodGet && r.URL.Path == "/repos/acme/widgets/pulls" && r.URL.Query().Get("per_page") == "1":
			h.rest++
			w.Header().Set("ETag", `"p1"`)
			if r.Header.Get("If-None-Match") == `"p1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		default:
			rest.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(h.srv.Close)
	return h
}

func (h *mirrorHub) node() string {
	return `{"number":7,"title":"Add widgets","url":"https://github.example/acme/widgets/pull/7","state":"OPEN","isDraft":false,
 "headRefName":"foreman/r12-widgets","headRefOid":"s7","baseRefName":"main","author":{"login":"foreman-bot"},
 "createdAt":"2027-01-14T10:00:00Z","updatedAt":"2027-01-14T11:00:00Z","mergedAt":null,"closedAt":null,
 "reviewDecision":"APPROVED","commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"` + h.ci + `"}}}]}}`
}

func (h *mirrorHub) setCI(ci string) {
	h.mu.Lock()
	h.ci = ci
	h.mu.Unlock()
}

func (h *mirrorHub) calls() (graphql, rest int) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.graphql, h.rest
}

// test:gh-mirror-feeds-prs-endpoint (D-494): from the daemon's mirror tick to
// the endpoint the web console reads. The served project is read through the
// real forge ops and shows on /v1/prs with the sync time; a tick inside the
// interval and reading the page cost GitHub nothing; a pending check is read
// again once the interval has passed.
func TestGhMirrorFeedsPrsEndpoint(t *testing.T) {
	t.Parallel()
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
	read := func() server.PRs {
		t.Helper()
		rec := httptest.NewRecorder()
		server.Source{Work: a.Stores.Work, Clock: clk, Home: cfg.Home, Loc: time.UTC}.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, server.PRsPath, nil))
		var got server.PRs
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%v: %s", err, rec.Body)
		}
		return got
	}
	tick := func() {
		a.StartGHMirror(ctx, cfg)
		a.WaitBackground()
	}

	tick()
	got := read()
	if len(got.Projects) != 1 || got.Projects[0].Project != "p" || got.Projects[0].Repo != "acme/widgets" || got.Projects[0].SyncError != "" {
		t.Fatalf("projects = %+v", got.Projects)
	}
	if want := clk.Now().UTC().Format(time.RFC3339); got.Projects[0].LastSyncedAt != want {
		t.Fatalf("last_synced_at = %q, want %q", got.Projects[0].LastSyncedAt, want)
	}
	p := got.Projects[0].PRs
	if len(p) != 1 || p[0].Number != 7 || p[0].CI != "pending" || p[0].Review != "approved" || p[0].State != "open" ||
		!strings.HasSuffix(p[0].URL, "/pull/7") || p[0].HeadBranch != "foreman/r12-widgets" {
		t.Fatalf("prs = %+v", p)
	}
	if g, _ := gh.calls(); g != 1 {
		t.Fatalf("graphql calls = %d, want 1", g)
	}

	// Reading the page again, and a tick inside the interval, ask GitHub nothing.
	read()
	clk.Advance(mirror.Interval - time.Second)
	tick()
	if g, r := gh.calls(); g != 1 || r != 0 {
		t.Fatalf("calls inside the interval: %d graphql, %d rest", g, r)
	}

	// After the interval the pending check is read again and the finished run shows.
	gh.setCI("SUCCESS")
	clk.Advance(time.Second)
	tick()
	if g, _ := gh.calls(); g != 2 {
		t.Fatalf("graphql calls = %d, want 2", g)
	}
	if got = read(); got.Projects[0].PRs[0].CI != "success" || got.Projects[0].LastSyncedAt != clk.Now().UTC().Format(time.RFC3339) {
		t.Fatalf("after the run finished: %+v", got.Projects[0])
	}
}
