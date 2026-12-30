package ops

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/resource/meter"
)

const mirrorNode7 = `{"number":7,"title":"Add widgets","url":"https://github.example/acme/widgets/pull/7","state":"OPEN","isDraft":true,
   "headRefName":"foreman/r12-widgets","headRefOid":"s7","baseRefName":"main","author":{"login":"foreman-bot"},
   "createdAt":"2026-12-01T10:00:00Z","updatedAt":"2026-12-02T10:00:00Z","mergedAt":null,"closedAt":null,
   "reviewDecision":"REVIEW_REQUIRED",
   "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"EXPECTED"}}}]}}`

const mirrorBody = `{"data":{"repository":{
 "open":{"nodes":[` + mirrorNode7 + `]},
 "recent":{"nodes":[` + mirrorNode7 + `,
  {"number":6,"title":"Fix gadget","url":"https://github.example/acme/widgets/pull/6","state":"MERGED","isDraft":false,
   "headRefName":"foreman/r11-gadget","headRefOid":"s6","baseRefName":"main","author":null,
   "createdAt":"2026-11-30T10:00:00Z","updatedAt":"2026-12-01T09:00:00Z","mergedAt":"2026-12-01T09:00:00Z","closedAt":"2026-12-01T09:00:00Z",
   "reviewDecision":"APPROVED",
   "commits":{"nodes":[{"commit":{"statusCheckRollup":{"state":"SUCCESS"}}}]}},
  {"number":5,"title":"Old idea","url":"https://github.example/acme/widgets/pull/5","state":"CLOSED","isDraft":false,
   "headRefName":"idea","headRefOid":"s5","baseRefName":"main","author":{"login":"alice"},
   "createdAt":"2026-11-01T10:00:00Z","updatedAt":"2026-11-02T09:00:00Z","mergedAt":null,"closedAt":"2026-11-02T09:00:00Z",
   "reviewDecision":null,"commits":{"nodes":[]}}]}},
 "rateLimit":{"cost":1,"remaining":4990,"limit":5000,"resetAt":"2026-12-02T11:00:00Z"}}}`

// One GraphQL query returns every PR of a repo with state, CI, review and
// times, settled by its returned cost (D-494).
func TestForgePrMirrorQuery(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	r.f.routes["POST /graphql"] = route{body: mirrorBody}
	res, err := r.o.PRMirror(context.Background(), call(), repo())
	if err != nil {
		t.Fatal(err)
	}
	if len(res.PRs) != 3 {
		t.Fatalf("open and recent must be merged by number: %+v", res.PRs)
	}
	byN := map[int]MirrorPR{}
	for _, p := range res.PRs {
		byN[p.Number] = p
	}
	p7, p6, p5 := byN[7], byN[6], byN[5]
	if p7.State != "open" || !p7.Draft || p7.CI != "pending" || p7.Review != "review_required" || p7.Author != "foreman-bot" ||
		p7.HeadBranch != "foreman/r12-widgets" || p7.BaseBranch != "main" || p7.UpdatedAt != "2026-12-02T10:00:00Z" || p7.MergedAt != "" {
		t.Fatalf("pr 7 = %+v", p7)
	}
	if p6.State != "merged" || p6.CI != "success" || p6.Review != "approved" || p6.MergedAt != "2026-12-01T09:00:00Z" || p6.Author != "" {
		t.Fatalf("pr 6 = %+v", p6)
	}
	if p5.State != "closed" || p5.CI != "none" || p5.Review != "" || p5.ClosedAt == "" {
		t.Fatalf("pr 5 = %+v", p5)
	}
	if res.Cost != 1 || res.Remaining != 4990 || res.Limit != 5000 || res.ResetAt.UTC().Format("2006-01-02T15:04:05Z") != "2026-12-02T11:00:00Z" {
		t.Fatalf("rate limit = %+v", res)
	}
	if got := r.settled("github/graphql"); got != 1 {
		t.Fatalf("settled graphql = %d, want the returned cost 1", got)
	}
	if r.settled("github/rest") != 0 {
		t.Fatal("REST charged for a GraphQL call")
	}
	if q := r.f.bodies["POST /graphql"]; !strings.Contains(q, "rateLimit{") {
		t.Fatalf("query lacks rateLimit: %s", q)
	}
}

// The change detector is a conditional GET: a 304 is not a change and costs
// no REST budget.
func TestForgePrRecentChangeDetector(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, true)
	const path = "GET /repos/acme/widgets/pulls"
	r.f.routes[path] = route{body: `[]`, etag: `"l1"`}
	changed, err := r.o.PRRecentChanged(ctx, call(), repo())
	if err != nil || !changed {
		t.Fatalf("first look: changed=%v err=%v", changed, err)
	}
	if q := r.f.log[0]; !strings.Contains(q, "state=all") || !strings.Contains(q, "sort=updated") || !strings.Contains(q, "per_page=1") {
		t.Fatalf("request = %s", q)
	}
	used, _ := r.m.Get("github/rest")
	changed, err = r.o.PRRecentChanged(ctx, call(), repo())
	if err != nil || changed {
		t.Fatalf("second look: changed=%v err=%v", changed, err)
	}
	if after, _ := r.m.Get("github/rest"); after.Used != used.Used {
		t.Fatalf("304 consumed budget: %d -> %d", used.Used, after.Used)
	}
	r.f.routes[path] = route{body: `[{"number":1}]`, etag: `"l2"`}
	if changed, err = r.o.PRRecentChanged(ctx, call(), repo()); err != nil || !changed {
		t.Fatalf("after a new etag: changed=%v err=%v", changed, err)
	}
}

// Live fault 2026-12-17: the 5 minute change probe keeps the REST reading fresh
// while the GraphQL reading, which only a GraphQL call or /rate_limit renews,
// ages past StaleAfter; the gate then answered "stale:github/graphql" to every
// mirror read and EnsureFresh never fired because it only looked at REST.
func TestForgeEnsureFreshRenewsStaleGraphqlReading(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	r.f.routes["GET /rate_limit"] = route{body: `{"resources":{"core":{"limit":5000,"remaining":5000,"reset":1800003600},"graphql":{"limit":5000,"remaining":5000,"reset":1800003600}}}`}
	r.f.routes["POST /graphql"] = route{body: mirrorBody}
	r.clk.Advance(StaleAfter + time.Minute)
	// the probe just refreshed REST; GraphQL was last measured StaleAfter+1m ago
	r.m.IngestGitHub(client.ResREST, meter.GitHubLimits{Limit: 5000, Remaining: 5000, ResetUnix: t0().Add(time.Hour).Unix()}, r.clk.Now())
	if err := r.o.EnsureFresh(ctx); err != nil {
		t.Fatal(err)
	}
	if r.f.count("GET /rate_limit") != 1 {
		t.Fatalf("stale graphql reading not refreshed: %d /rate_limit calls", r.f.count("GET /rate_limit"))
	}
	if _, err := r.o.PRMirror(ctx, call(), repo()); err != nil {
		t.Fatalf("mirror read after refresh: %v", err)
	}
}
