package ops

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// className names the typed error (forge.yaml FG-5) an ops call returned.
func className(err error) string {
	var (
		rl client.RateLimited
		sl client.SecondaryLimited
		nf client.NotFound
		cf client.Conflict
		un client.Unprocessable
		ua client.Unauthorized
		hm client.HeadModified
		bm client.BaseModified
		nm client.NotMergeable
		tr client.Transient
		ap client.APIError
	)
	switch {
	case err == nil:
		return "nil"
	case errors.As(err, &rl):
		return "RateLimited"
	case errors.As(err, &sl):
		return "SecondaryLimited"
	case errors.As(err, &nf):
		return "NotFound"
	case errors.As(err, &cf):
		return "Conflict"
	case errors.As(err, &un):
		return "Unprocessable"
	case errors.As(err, &ua):
		return "Unauthorized"
	case errors.As(err, &hm):
		return "HeadModified"
	case errors.As(err, &bm):
		return "BaseModified"
	case errors.As(err, &nm):
		return "NotMergeable"
	case errors.As(err, &tr):
		return "Transient"
	case errors.As(err, &ap):
		return "APIError"
	}
	return "other:" + err.Error()
}

type answer struct {
	name   string
	status int
	body   string
	hdr    map[string]string
	want   string
}

// Answers every GitHub call can get, with the wording GitHub documents (the
// wording is unverified against the live service; see D-196).
func commonAnswers() []answer {
	return []answer{
		{"bad credentials", 401, `{"message":"Bad credentials"}`, nil, "Unauthorized"},
		{"permission 403", 403, `{"message":"Resource not accessible by personal access token"}`, nil, "Unauthorized"},
		{"primary rate limit 403", 403, `{"message":"API rate limit exceeded for user ID 1."}`, map[string]string{"X-RateLimit-Remaining": "0"}, "RateLimited"},
		{"secondary rate limit 403", 403, `{"message":"You have exceeded a secondary rate limit. Please wait a few minutes before you try again."}`, map[string]string{"Retry-After": "30"}, "SecondaryLimited"},
		{"secondary rate limit 403 with docs url", 403, `{"message":"You have exceeded a secondary rate limit.","documentation_url":"https://docs.github.com/rest/overview/rate-limits-for-the-rest-api#about-secondary-rate-limits"}`, map[string]string{"Retry-After": "30"}, "SecondaryLimited"},
		{"403 with Retry-After only", 403, `{"message":"Forbidden"}`, map[string]string{"Retry-After": "30"}, "SecondaryLimited"},
		{"429", 429, `{"message":"Too Many Requests"}`, map[string]string{"Retry-After": "30"}, "RateLimited"},
		{"not found", 404, `{"message":"Not Found"}`, nil, "NotFound"},
		{"500", 500, `{"message":"Server Error"}`, nil, "Transient"},
		{"502", 502, `<html>Bad Gateway</html>`, nil, "Transient"},
		{"503", 503, `{"message":"Service Unavailable"}`, nil, "Transient"},
		{"validation 422", 422, `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"No commits between main and foreman/r1"}]}`, nil, "Unprocessable"},
	}
}

func refusalAnswers() []answer {
	return []answer{
		{"head modified 409", 409, `{"message":"Head branch was modified. Review and try the merge again."}`, nil, "HeadModified"},
		{"head sha mismatch 422", 422, `{"message":"expected head sha didn't match current head ref."}`, nil, "HeadModified"},
		{"merge conflict 422", 422, `{"message":"merge conflict between base and head"}`, nil, "Conflict"},
		{"base modified 405", 405, `{"message":"Base branch was modified. Review and try the merge again."}`, nil, "BaseModified"},
		{"not mergeable 405", 405, `{"message":"Pull Request is not mergeable"}`, nil, "NotMergeable"},
		{"review required 405", 405, `{"message":"At least 1 approving review is required by reviewers with write access."}`, nil, "NotMergeable"},
		{"checks expected 405", 405, `{"message":"Required status check \"ci\" is expected."}`, nil, "NotMergeable"},
	}
}

func run(t *testing.T, key string, a answer, do func(r *rig) error) {
	t.Run(a.name, func(t *testing.T) {
		r := newRig(t, false)
		r.f.routes[key] = route{status: a.status, body: a.body, hdr: a.hdr}
		if got := className(do(r)); got != a.want {
			t.Fatalf("%d %s: class = %s, want %s", a.status, a.body, got, a.want)
		}
	})
}

// test:forge-status-table-merge (D-196): every status PRMerge and
// PRUpdateBranch can get has a typed class; the 405 and 409 refusals are told
// apart by GitHub's text.
func TestForgeStatusTableMerge(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	all := append(commonAnswers(), refusalAnswers()...)
	for _, a := range all {
		a := a
		t.Run("merge", func(t *testing.T) {
			run(t, "PUT /repos/acme/widgets/pulls/7/merge", a, func(r *rig) error {
				_, err := r.o.PRMerge(ctx, call(), repo(), 7, "abc", "squash", checked(t, ""))
				return err
			})
		})
		t.Run("update-branch", func(t *testing.T) {
			run(t, "PUT /repos/acme/widgets/pulls/7/update-branch", a, func(r *rig) error {
				_, err := r.o.PRUpdateBranch(ctx, call(), repo(), 7, "abc")
				return err
			})
		})
	}
}

// test:forge-status-table-pr (D-196): PRGet, PRCreate and PRListOpen give the
// common classes, and a 422 on create keeps GitHub's reason in the message.
func TestForgeStatusTablePr(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, a := range commonAnswers() {
		t.Run("get/"+a.name, func(t *testing.T) {
			run(t, "GET /repos/acme/widgets/pulls/7", a, func(r *rig) error {
				_, err := r.o.PRGet(ctx, call(), repo(), 7)
				return err
			})
		})
		t.Run("create/"+a.name, func(t *testing.T) {
			run(t, "POST /repos/acme/widgets/pulls", a, func(r *rig) error {
				_, err := r.o.PRCreate(ctx, call(), repo(), NewPR{Title: checked(t, "t"), Head: "foreman/r1", Base: "main", Body: checked(t, "")})
				return err
			})
		})
		t.Run("list/"+a.name, func(t *testing.T) {
			run(t, "GET /repos/acme/widgets/pulls", a, func(r *rig) error {
				_, err := r.o.PRListOpen(ctx, call(), repo())
				return err
			})
		})
	}
	r := newRig(t, false)
	r.f.routes["POST /repos/acme/widgets/pulls"] = route{status: 422, body: `{"message":"Validation Failed","errors":[{"resource":"PullRequest","code":"custom","message":"A pull request already exists for acme:foreman/r1."}]}`}
	_, err := r.o.PRCreate(ctx, call(), repo(), NewPR{Title: checked(t, "t"), Head: "foreman/r1", Base: "main", Body: checked(t, "")})
	if className(err) != "Unprocessable" || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("create 422 = %v", err)
	}
}

// test:forge-422-merge-conflict-is-conflict (D-191): GitHub's 422 "merge
// conflict between base and head" from update-branch and merge is a Conflict;
// the head sha mismatch 422 is HeadModified (D-196), not a conflict.
func TestForge422MergeConflictIsConflict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	for _, a := range refusalAnswers()[1:3] {
		for _, op := range []string{"update-branch", "merge"} {
			t.Run(a.name+"/"+op, func(t *testing.T) {
				run(t, "PUT /repos/acme/widgets/pulls/7/"+op, a, func(r *rig) error {
					if op == "merge" {
						_, err := r.o.PRMerge(ctx, call(), repo(), 7, "abc", "squash", checked(t, ""))
						return err
					}
					_, err := r.o.PRUpdateBranch(ctx, call(), repo(), 7, "abc")
					return err
				})
			})
		}
	}
}

// test:forge-status-table-update-noop (D-196): update-branch answering 422
// "no new commits to merge" means the branch is current, not an error.
func TestForgeStatusTableUpdateNoop(t *testing.T) {
	t.Parallel()
	r := newRig(t, false)
	r.f.routes["PUT /repos/acme/widgets/pulls/7/update-branch"] = route{status: 422, body: `{"message":"There are no new commits on the base branch."}`}
	msg, err := r.o.PRUpdateBranch(context.Background(), call(), repo(), 7, "abc")
	if err != nil || msg == "" {
		t.Fatalf("PRUpdateBranch = %q, %v", msg, err)
	}
}

// test:forge-text-limits (D-196): PR title, PR body and comment bodies over
// GitHub's limits are cut at the boundary (head kept, tail says so) instead
// of being sent to a 422.
func TestForgeTextLimits(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	long := strings.Repeat("中", MaxBodyChars+500)
	r := newRig(t, false)
	r.f.routes["POST /repos/acme/widgets/pulls"] = route{status: 201, body: `{"number":7}`}
	r.f.routes["POST /repos/acme/widgets/issues/7/comments"] = route{status: 201, body: `{"id":1}`}
	r.f.routes["PATCH /repos/acme/widgets/pulls/7"] = route{body: `{"number":7}`}
	if _, err := r.o.PRCreate(ctx, call(), repo(), NewPR{Title: checked(t, strings.Repeat("t", 400)), Head: "h", Base: "main", Body: checked(t, long)}); err != nil {
		t.Fatal(err)
	}
	if err := r.o.PRComment(ctx, call(), repo(), 7, checked(t, long)); err != nil {
		t.Fatal(err)
	}
	if err := r.o.PRBodyUpdate(ctx, call(), repo(), 7, checked(t, long)); err != nil {
		t.Fatal(err)
	}
	for key, field := range map[string]string{"POST /repos/acme/widgets/pulls": "body", "POST /repos/acme/widgets/issues/7/comments": "body", "PATCH /repos/acme/widgets/pulls/7": "body"} {
		var sent map[string]any
		_ = json.Unmarshal([]byte(r.f.bodies[key]), &sent)
		s, _ := sent[field].(string)
		if n := utf8.RuneCountInString(s); n > MaxBodyChars || !strings.HasPrefix(s, "中中中") || !strings.Contains(s, "truncated") {
			t.Errorf("%s: sent %d chars, cut tail present = %v", key, n, strings.Contains(s, "truncated"))
		}
	}
	var sent map[string]any
	_ = json.Unmarshal([]byte(r.f.bodies["POST /repos/acme/widgets/pulls"]), &sent)
	if n := utf8.RuneCountInString(sent["title"].(string)); n != MaxTitleChars {
		t.Errorf("title = %d chars", n)
	}
	if got := LimitBody("short"); got != "short" {
		t.Errorf("short text changed: %q", got)
	}
}

// test:forge-list-pagination (D-196): PRListOpen and ChecksForRef follow the
// Link header, so a failing check on page 2 is not hidden.
func TestForgeListPagination(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r := newRig(t, false)
	next := `<http://x/repos/acme/widgets/pulls?page=2>; rel="next"`
	r.f.routes["GET /repos/acme/widgets/pulls"] = route{body: `[{"number":1}]`, hdr: map[string]string{"Link": next},
		page2: &route{body: `[{"number":2}]`}}
	prs, err := r.o.PRListOpen(ctx, call(), repo())
	if err != nil || len(prs) != 2 || prs[1].Number != 2 {
		t.Fatalf("PRListOpen = %+v, %v", prs, err)
	}
	next = `<http://x/repos/acme/widgets/commits/abc/check-runs?page=2>; rel="next"`
	r.f.routes["GET /repos/acme/widgets/commits/abc/check-runs"] = route{
		body: `{"total_count":2,"check_runs":[{"id":1,"status":"completed","conclusion":"success"}]}`, hdr: map[string]string{"Link": next},
		page2: &route{body: `{"total_count":2,"check_runs":[{"id":2,"status":"completed","conclusion":"failure"}]}`}}
	cs, err := r.o.ChecksForRef(ctx, call(), repo(), "abc")
	if err != nil || len(cs) != 2 || cs[1].Conclusion != "failure" {
		t.Fatalf("ChecksForRef = %+v, %v", cs, err)
	}
}
