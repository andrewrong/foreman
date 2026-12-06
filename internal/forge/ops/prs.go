package ops

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/privguard"
)

// PR is the subset of a pull request foreman reads.
type PR struct {
	Number         int       `json:"number"`
	State          string    `json:"state"`
	Title          string    `json:"title"`
	Body           string    `json:"body"`
	Draft          bool      `json:"draft"`
	Merged         bool      `json:"merged"`
	Mergeable      *bool     `json:"mergeable"`
	MergeableState string    `json:"mergeable_state"`
	HTMLURL        string    `json:"html_url"`
	Head           Ref       `json:"head"`
	Base           Ref       `json:"base"`
	CreatedAt      time.Time `json:"created_at"`       // D-186
	MergeSHA       string    `json:"merge_commit_sha"` // the merge commit of a merged PR (D-331)
}

// Ref is a PR head or base.
type Ref struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

// NewPR is the OP-01 request. Title and Body are the free text that reaches
// GitHub, so they are privguard.Checked (D-126 5).
type NewPR struct {
	Title privguard.Checked
	Head  string
	Base  string
	Body  privguard.Checked
	Draft bool
}

// MergeResult is the OP-04 response.
type MergeResult struct {
	SHA     string `json:"sha"`
	Merged  bool   `json:"merged"`
	Message string `json:"message"`
}

func toPR(p *github.PullRequest) PR {
	return PR{
		Number: p.GetNumber(), State: p.GetState(), Title: p.GetTitle(), Body: p.GetBody(), Draft: p.GetDraft(), Merged: p.GetMerged(),
		Mergeable: p.Mergeable, MergeableState: p.GetMergeableState(), HTMLURL: p.GetHTMLURL(),
		Head:      Ref{Ref: p.GetHead().GetRef(), SHA: p.GetHead().GetSHA()},
		Base:      Ref{Ref: p.GetBase().GetRef(), SHA: p.GetBase().GetSHA()},
		CreatedAt: p.GetCreatedAt().Time, MergeSHA: p.GetMergeCommitSHA(),
	}
}

// Checker makes the free text of the write operations privguard.Checked
// (P2 plus the owner's terms list, D-126 5).
type Checker = privguard.Checker

// Check is c.Check for one text; a nil Checker fails closed.
func Check(c Checker, text string) (privguard.Checked, error) {
	out, _, err := privguard.CheckText(c, text)
	return out, err
}

// PRCreate is OP-01.
func (o *Ops) PRCreate(ctx context.Context, call Call, r Repo, in NewPR) (PR, error) {
	var pr PR
	title, body := LimitTitle(in.Title.String()), LimitBody(in.Body.String())
	err := o.do(ctx, call, opPRCreate(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		p, resp, err := gh.PullRequests.Create(ctx, r.Owner, r.Name, github.CreatePullRequest{
			Title: &title, Head: in.Head, Base: in.Base, Body: &body, Draft: &in.Draft,
		})
		if p != nil {
			pr = toPR(p)
		}
		return resp, err
	})
	return pr, err
}

// PRListOpen is OP-02: all open PRs, 100 per page, conditional GET. The list
// has no mergeable or check data (FG-7).
func (o *Ops) PRListOpen(ctx context.Context, call Call, r Repo) ([]PR, error) {
	var prs []PR
	for page := 1; page > 0; {
		next := 0
		err := o.do(ctx, call, opPRListOpen(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
			ps, resp, err := gh.PullRequests.List(ctx, r.Owner, r.Name, &github.PullRequestListOptions{
				State: "open", ListOptions: github.ListOptions{PerPage: 100, Page: page},
			})
			for _, p := range ps {
				prs = append(prs, toPR(p))
			}
			if resp != nil {
				next = resp.NextPage
			}
			return resp, err
		})
		if err != nil {
			return prs, err
		}
		page = next
	}
	return prs, nil
}

// PRGet is OP-03.
func (o *Ops) PRGet(ctx context.Context, call Call, r Repo, n int) (PR, error) {
	var pr PR
	err := o.do(ctx, call, opPRGet(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		p, resp, err := gh.PullRequests.Get(ctx, r.Owner, r.Name, n)
		if p != nil {
			pr = toPR(p)
		}
		return resp, err
	})
	return pr, err
}

// PRMerge is OP-04. sha pins the head: a changed head gives
// client.HeadModified (409). See refusal for the other refusals.
// message is the body of the squash commit (empty: GitHub's default).
func (o *Ops) PRMerge(ctx context.Context, call Call, r Repo, n int, sha, method string, message privguard.Checked) (MergeResult, error) {
	if method == "" {
		method = "squash"
	}
	var res MergeResult
	err := o.do(ctx, call, opPRMerge(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		m, resp, err := gh.PullRequests.Merge(ctx, r.Owner, r.Name, n, message.String(), &github.PullRequestOptions{SHA: sha, MergeMethod: method})
		if m != nil {
			res = MergeResult{SHA: m.GetSHA(), Merged: m.GetMerged(), Message: m.GetMessage()}
		}
		return resp, err
	})
	return res, refusal(err)
}

// refusal gives the refusals of merge and update-branch their class (D-196):
// 409 or 422 on the pinned head sha is client.HeadModified; 405 "Base branch
// was modified" is client.BaseModified; any other 405 is client.NotMergeable;
// 422 "merge conflict between base and head" is client.Conflict. Other 422s
// (validation) stay client.Unprocessable.
func refusal(err error) error {
	var c client.Conflict
	var u client.Unprocessable
	var api client.APIError
	switch {
	case errors.As(err, &c):
		return client.HeadModified{Base: c.Base}
	case errors.As(err, &u):
		m := strings.ToLower(u.Message)
		switch {
		case strings.Contains(m, "merge conflict"):
			return client.Conflict{Base: u.Base}
		case strings.Contains(m, "head sha") || strings.Contains(m, "head branch was modified"):
			return client.HeadModified{Base: u.Base}
		}
	case errors.As(err, &api) && api.Status == http.StatusMethodNotAllowed:
		if strings.Contains(strings.ToLower(api.Message), "base branch was modified") {
			return client.BaseModified{Base: api.Base}
		}
		return client.NotMergeable{Base: api.Base}
	}
	return err
}

// PRUpdateBranch is OP-05; it returns GitHub's message (202 when queued).
func (o *Ops) PRUpdateBranch(ctx context.Context, call Call, r Repo, n int, expectedHead string) (string, error) {
	var msg string
	err := o.do(ctx, call, opPRUpdateBranch(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		body := github.UpdatePullRequestBranchRequest{}
		if expectedHead != "" {
			body.ExpectedHeadSHA = &expectedHead
		}
		out, resp, err := gh.PullRequests.UpdateBranch(ctx, r.Owner, r.Name, n, body)
		var acc *github.AcceptedError // 202: queued, the payload is in Raw
		if errors.As(err, &acc) {
			var m struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(acc.Raw, &m)
			msg, err = m.Message, nil
		} else if out != nil {
			msg = out.GetMessage()
		}
		return resp, err
	})
	var u client.Unprocessable
	if errors.As(err, &u) && strings.Contains(strings.ToLower(u.Message), "no new commits") {
		return "branch already up to date", nil // 422: nothing to merge in
	}
	return msg, refusal(err)
}

// PRComment is OP-06.
func (o *Ops) PRComment(ctx context.Context, call Call, r Repo, n int, text privguard.Checked) error {
	return o.do(ctx, call, opPRComment(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		_, resp, err := gh.Issues.CreateComment(ctx, r.Owner, r.Name, n, github.IssueCommentRequest{Body: LimitBody(text.String())})
		return resp, err
	})
}

// PRBodyUpdate is OP-16: replace the body of an open PR (D-137 4).
func (o *Ops) PRBodyUpdate(ctx context.Context, call Call, r Repo, n int, body privguard.Checked) error {
	text := LimitBody(body.String())
	return o.do(ctx, call, opPRBodyUpdate(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		_, resp, err := gh.PullRequests.Edit(ctx, r.Owner, r.Name, n, &github.PullRequest{Body: &text})
		return resp, err
	})
}

// PRClose is OP-13.
func (o *Ops) PRClose(ctx context.Context, call Call, r Repo, n int) error {
	return o.do(ctx, call, opPRClose(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		state := "closed"
		_, resp, err := gh.PullRequests.Edit(ctx, r.Owner, r.Name, n, &github.PullRequest{State: &state})
		return resp, err
	})
}

// RefDelete is OP-14: delete the remote branch refs/heads/<branch>.
func (o *Ops) RefDelete(ctx context.Context, call Call, r Repo, branch string) error {
	return o.do(ctx, call, opRefDelete(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		return gh.Git.DeleteRef(ctx, r.Owner, r.Name, "heads/"+branch)
	})
}

// Protection is the OP-12 outcome (D-050): Available is false when GitHub
// answers 403 or 404 ("protection: unavailable"). PlanUnavailable is set when
// the 403 says the repository's plan has no branch protection at all (D-327).
// Denied is set when the token is refused the read (permission 403 or 401), so
// the caller can tell "not allowed to look" from an unprotected branch (D-328).
type Protection struct {
	Available       bool
	PlanUnavailable bool
	Denied          bool
	Raw             []byte
}

// RepoPrivate is OP-17: whether the repository is private (D-328). A failed
// read is an error, never "public".
func (o *Ops) RepoPrivate(ctx context.Context, call Call, r Repo) (bool, error) {
	private := false
	err := o.do(ctx, call, opRepoGet(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		rp, resp, err := gh.Repositories.Get(ctx, r.Owner, r.Name)
		if err == nil {
			private = rp.GetPrivate()
		}
		return resp, err
	})
	return private, err
}

// BranchProtectionGet is OP-12.
func (o *Ops) BranchProtectionGet(ctx context.Context, call Call, r Repo, branch string) (Protection, error) {
	var raw []byte
	err := o.do(ctx, call, opBranchProt(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		p, resp, err := gh.Repositories.GetBranchProtection(ctx, r.Owner, r.Name, branch)
		if err == nil {
			raw, err = json.Marshal(p)
		}
		return resp, err
	})
	var nf client.NotFound
	var ua client.Unauthorized
	var pu client.PlanUnavailable
	if errors.As(err, &pu) {
		return Protection{PlanUnavailable: true}, nil
	}
	if errors.As(err, &ua) {
		return Protection{Denied: true}, nil
	}
	if errors.As(err, &nf) || errors.Is(err, github.ErrBranchNotProtected) {
		return Protection{}, nil
	}
	if err != nil {
		return Protection{}, err
	}
	return Protection{Available: true, Raw: raw}, nil
}
