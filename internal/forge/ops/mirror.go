package ops

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"github.com/shurcooL/githubv4"

	"github.com/andrewrong/foreman/internal/forge/client"
)

// The GitHub mirror (D-494) reads the pull requests of a repository for the web
// console's cache. OP-18 is the cheap change detector and OP-19 the one GraphQL
// query that replaces the open list, the recent list and a check read per PR
// (FG-8: three or more REST calls).

func opPRRecent() spec {
	return spec{id: "OP-18"}
}

// PRRecentChanged is OP-18: the most recently updated PR of the repository by a
// conditional GET. changed is false only when GitHub answered 304 from the ETag
// cache (not counted against the limit); it is a change detector, not a source.
func (o *Ops) PRRecentChanged(ctx context.Context, call Call, r Repo) (changed bool, err error) {
	err = o.do(ctx, call, opPRRecent(), func(ctx context.Context, gh *github.Client) (*github.Response, error) {
		_, resp, err := gh.PullRequests.List(ctx, r.Owner, r.Name, &github.PullRequestListOptions{
			State: "all", Sort: "updated", Direction: "desc", ListOptions: github.ListOptions{PerPage: 1},
		})
		changed = resp == nil || resp.Header.Get(client.CacheHitHeader) == ""
		return resp, err
	})
	return changed, err
}

// MirrorPR is one pull request as the mirror stores it. Times are RFC3339 UTC,
// "" when absent; State is open, merged or closed; CI is success, failure,
// pending, error or none; Review is approved, changes_requested,
// review_required or "".
type MirrorPR struct {
	Number     int
	Title      string
	URL        string
	Author     string
	State      string
	Draft      bool
	HeadBranch string
	HeadSHA    string
	BaseBranch string
	CI         string
	Review     string
	CreatedAt  string
	UpdatedAt  string
	MergedAt   string
	ClosedAt   string
}

// MirrorResult is what OP-19 returns: the PRs and the rate limit it left.
type MirrorResult struct {
	PRs       []MirrorPR
	Cost      int
	Remaining int
	Limit     int
	ResetAt   time.Time
}

type mirrorNode struct {
	Number      int    `graphql:"number"`
	Title       string `graphql:"title"`
	URL         string `graphql:"url"`
	State       string `graphql:"state"`
	IsDraft     bool   `graphql:"isDraft"`
	HeadRefName string `graphql:"headRefName"`
	HeadRefOid  string `graphql:"headRefOid"`
	BaseRefName string `graphql:"baseRefName"`
	Author      *struct {
		Login string
	} `graphql:"author"`
	CreatedAt      string  `graphql:"createdAt"`
	UpdatedAt      string  `graphql:"updatedAt"`
	MergedAt       *string `graphql:"mergedAt"`
	ClosedAt       *string `graphql:"closedAt"`
	ReviewDecision *string `graphql:"reviewDecision"`
	Commits        struct {
		Nodes []struct {
			Commit struct {
				StatusCheckRollup *struct {
					State string
				}
			}
		}
	} `graphql:"commits(last: 1)"`
}

// mirrorQuery reads 50 PRs for each of the two lists (the page size is part of
// the graphql tags below and of the OP-19 contract).
type mirrorQuery struct {
	Repository struct {
		Open struct {
			Nodes []mirrorNode
		} `graphql:"open: pullRequests(first: 50, states: OPEN, orderBy: {field: UPDATED_AT, direction: DESC})"`
		Recent struct {
			Nodes []mirrorNode
		} `graphql:"recent: pullRequests(first: 50, orderBy: {field: UPDATED_AT, direction: DESC})"`
	} `graphql:"repository(owner: $owner, name: $name)"`
	RateLimit struct {
		Cost      int
		Remaining int
		Limit     int
		ResetAt   string
	}
}

// PRMirror is OP-19: the open PRs and the most recently updated PRs of any state
// of one repository, each with its check rollup and review decision, in one
// GraphQL query settled by the cost GitHub reports.
func (o *Ops) PRMirror(ctx context.Context, call Call, r Repo) (MirrorResult, error) {
	var q mirrorQuery
	vars := map[string]any{"owner": githubv4.String(r.Owner), "name": githubv4.String(r.Name)}
	err := o.run(ctx, call, opGraphQL(), func(ctx context.Context) (*http.Response, int64, error) {
		err := o.c.GraphQL().Query(ctx, &q, vars)
		var ue *url.Error
		if errors.As(err, &ue) { // never reached the server: nothing was counted
			return nil, 0, err
		}
		return &http.Response{Header: http.Header{}}, int64(q.RateLimit.Cost), err
	})
	if err != nil {
		return MirrorResult{}, err
	}
	res := MirrorResult{Cost: q.RateLimit.Cost, Remaining: q.RateLimit.Remaining, Limit: q.RateLimit.Limit}
	res.ResetAt, _ = time.Parse(time.RFC3339, q.RateLimit.ResetAt)
	seen := map[int]bool{}
	for _, n := range slices.Concat(q.Repository.Open.Nodes, q.Repository.Recent.Nodes) {
		if !seen[n.Number] {
			seen[n.Number] = true
			res.PRs = append(res.PRs, n.pr())
		}
	}
	return res, nil
}

func (n mirrorNode) pr() MirrorPR {
	p := MirrorPR{
		Number: n.Number, Title: n.Title, URL: n.URL, State: strings.ToLower(n.State), Draft: n.IsDraft,
		HeadBranch: n.HeadRefName, HeadSHA: n.HeadRefOid, BaseBranch: n.BaseRefName,
		CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt, CI: "none",
	}
	if n.Author != nil {
		p.Author = n.Author.Login
	}
	if n.MergedAt != nil {
		p.MergedAt = *n.MergedAt
	}
	if n.ClosedAt != nil {
		p.ClosedAt = *n.ClosedAt
	}
	if n.ReviewDecision != nil {
		p.Review = strings.ToLower(*n.ReviewDecision)
	}
	if len(n.Commits.Nodes) > 0 && n.Commits.Nodes[0].Commit.StatusCheckRollup != nil {
		switch s := n.Commits.Nodes[0].Commit.StatusCheckRollup.State; s {
		case "SUCCESS":
			p.CI = "success"
		case "FAILURE":
			p.CI = "failure"
		case "ERROR":
			p.CI = "error"
		case "PENDING", "EXPECTED":
			p.CI = "pending"
		}
	}
	return p
}
