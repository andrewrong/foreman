package server

import (
	"context"
	"database/sql"
	"sort"
	"time"
)

// topTokenReqs is how many requirements the usage card lists.
const topTokenReqs = 5

// TokenUsage is today's token use for the web usage card (D-504): input plus
// output tokens of every Run started today, and the heaviest requirements.
type TokenUsage struct {
	TodayTokens int64      `json:"today_tokens"`
	TodayRuns   int        `json:"today_runs"`
	Top         []TokenReq `json:"top"`
}

// TokenReq is one requirement's share of today's tokens. Title is empty when
// the requirement is no longer active.
type TokenReq struct {
	ReqID  string `json:"req_id"`
	Title  string `json:"title,omitempty"`
	Tokens int64  `json:"tokens"`
	Runs   int    `json:"runs"`
}

// loadTokens sums runs.usage (the counts the scheduler records per Run) for
// the Runs started since local midnight; cache tokens are not counted.
func loadTokens(ctx context.Context, tx *sql.Tx, now time.Time, loc *time.Location, reqs []Req) (TokenUsage, error) {
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	// Fetch from a day earlier: started_at is text with a zone, so the exact
	// cut is done on the parsed time below.
	rows, err := tx.QueryContext(ctx, `SELECT req_id, started_at,
		COALESCE(json_extract(usage, '$.input_tokens'), 0) + COALESCE(json_extract(usage, '$.output_tokens'), 0)
		FROM runs WHERE usage IS NOT NULL AND started_at >= ?`, today.Add(-24*time.Hour).UTC().Format(timeLayout))
	if err != nil {
		return TokenUsage{}, err
	}
	defer rows.Close()
	out := TokenUsage{Top: []TokenReq{}}
	by := map[string]*TokenReq{}
	for rows.Next() {
		var req, at string
		var tokens int64
		if err := rows.Scan(&req, &at, &tokens); err != nil {
			return TokenUsage{}, err
		}
		if parseTime(sql.NullString{String: at, Valid: true}).Before(today) {
			continue
		}
		out.TodayTokens += tokens
		out.TodayRuns++
		r := by[req]
		if r == nil {
			r = &TokenReq{ReqID: req}
			by[req] = r
		}
		r.Tokens += tokens
		r.Runs++
	}
	if err := rows.Err(); err != nil {
		return TokenUsage{}, err
	}
	title := map[string]string{}
	for _, r := range reqs {
		title[r.ID] = r.Title
	}
	for _, r := range by {
		r.Title = title[r.ReqID]
		out.Top = append(out.Top, *r)
	}
	sort.Slice(out.Top, func(i, j int) bool {
		if out.Top[i].Tokens != out.Top[j].Tokens {
			return out.Top[i].Tokens > out.Top[j].Tokens
		}
		return out.Top[i].ReqID < out.Top[j].ReqID
	})
	if len(out.Top) > topTokenReqs {
		out.Top = out.Top[:topTokenReqs]
	}
	return out, nil
}
