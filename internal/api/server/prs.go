package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
)

// PRsPath is the route of the GitHub mirror (D-494). It reads gh_pulls and
// gh_sync only; no request ever reaches GitHub.
const PRsPath = "/v1/prs"

// PRs is the mirror per project.
type PRs struct {
	Projects []PRProject `json:"projects"`
}

// PRProject is one mirrored repository: when it last synced successfully, the
// last error (empty after a success) and its PRs, newest update first.
type PRProject struct {
	Project      string `json:"project"`
	Repo         string `json:"repo"`
	LastSyncedAt string `json:"last_synced_at"`
	SyncError    string `json:"sync_error"`
	BackoffUntil string `json:"backoff_until"`
	PRs          []PR   `json:"prs"`
}

// PR is one mirrored pull request. ReqID is the requirement whose branch is
// the PR's head branch, empty for a PR foreman did not open.
type PR struct {
	Number     int    `json:"number"`
	Title      string `json:"title"`
	URL        string `json:"url"`
	Author     string `json:"author"`
	State      string `json:"state"`
	Draft      bool   `json:"draft"`
	HeadBranch string `json:"head_branch"`
	BaseBranch string `json:"base_branch"`
	CI         string `json:"ci"`
	Review     string `json:"review"`
	ReqID      string `json:"req_id"`
	CreatedAt  string `json:"created_at"`
	UpdatedAt  string `json:"updated_at"`
	MergedAt   string `json:"merged_at"`
}

// MirroredPRs reads the cache.
func (s Source) MirroredPRs(ctx context.Context) (PRs, error) {
	out := PRs{Projects: []PRProject{}}
	err := s.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.Query(`SELECT project, repo, last_ok_at, last_error, backoff_until FROM gh_sync ORDER BY project, repo`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			p := PRProject{PRs: []PR{}}
			if err := rows.Scan(&p.Project, &p.Repo, &p.LastSyncedAt, &p.SyncError, &p.BackoffUntil); err != nil {
				return err
			}
			out.Projects = append(out.Projects, p)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for i := range out.Projects {
			p := &out.Projects[i]
			prs, err := tx.Query(`SELECT number, title, url, author, state, draft, head_branch, base_branch, ci, review,
 COALESCE((SELECT id FROM requirements r WHERE r.branch = g.head_branch AND g.head_branch <> '' LIMIT 1), ''),
 created_at, updated_at, merged_at
FROM gh_pulls g WHERE repo = ? ORDER BY updated_at DESC, number DESC`, p.Repo)
			if err != nil {
				return err
			}
			for prs.Next() {
				var q PR
				if err := prs.Scan(&q.Number, &q.Title, &q.URL, &q.Author, &q.State, &q.Draft, &q.HeadBranch, &q.BaseBranch,
					&q.CI, &q.Review, &q.ReqID, &q.CreatedAt, &q.UpdatedAt, &q.MergedAt); err != nil {
					_ = prs.Close()
					return err
				}
				p.PRs = append(p.PRs, q)
			}
			if err := prs.Err(); err != nil {
				return err
			}
			_ = prs.Close()
		}
		return nil
	})
	return out, err
}

func (s Source) prsHandler(w http.ResponseWriter, r *http.Request) {
	prs, err := s.MirroredPRs(r.Context())
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(prs)
}
