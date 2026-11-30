package history

import (
	"context"
	"math"
	"sort"
	"time"
)

// Resource names of the model usage rows. They are attribution data, not
// admission resources: the Gate never sees them. Cost is kept in micro-USD
// so the integer column loses nothing that matters.
const (
	ResModelTokens = "usage/model/tokens"
	ResModelCost   = "usage/model/cost_microusd"
)

// Names of the GitHub resources whose settled calls the Gate records.
const (
	ResGitHubREST    = "github/rest"
	ResGitHubGraphQL = "github/graphql"
)

// RecordModel adds the usage of one ended model Run to its hour bucket.
func (h *History) RecordModel(ctx context.Context, at time.Time, project, stage string, tokens int64, costUSD float64) error {
	if err := h.Record(ctx, at, ResModelTokens, stage, project, tokens, 0); err != nil {
		return err
	}
	return h.Record(ctx, at, ResModelCost, stage, project, int64(math.Round(costUSD*1e6)), 0)
}

// series is consumed per project per bucket start (unix seconds).
type series map[string]map[int64]int64

// load sums the rows of a resource with from <= hour < to by project and by
// the bucket that bucketOf maps each hour to.
func (h *History) load(ctx context.Context, resource string, from, to time.Time, bucketOf func(time.Time) time.Time) (series, error) {
	rows, err := h.Query(ctx, resource, from, to)
	if err != nil {
		return nil, err
	}
	out := series{}
	for _, r := range rows {
		if out[r.Project] == nil {
			out[r.Project] = map[int64]int64{}
		}
		out[r.Project][bucketOf(r.Hour).Unix()] += r.Consumed
	}
	return out, nil
}

// baseline is the median of the buckets [first, cur) of one project, where
// first is the earliest bucket holding data (but not before from) and empty
// buckets count as zero. n is the number of buckets considered.
func baseline(s map[int64]int64, from, cur time.Time, next func(time.Time) time.Time) (median float64, n int) {
	first := cur
	for b := range s {
		if t := time.Unix(b, 0); t.Before(first) && !t.Before(from) {
			first = t
		}
	}
	var vals []float64
	for t := first; t.Before(cur); t = next(t) {
		vals = append(vals, float64(s[t.Unix()]))
	}
	return medianOf(vals), len(vals)
}

func medianOf(vals []float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	sort.Float64s(vals)
	m := len(vals) / 2
	if len(vals)%2 == 1 {
		return vals[m]
	}
	return (vals[m-1] + vals[m]) / 2
}

// LastHour is the consumption of a resource over the last 60 minutes, all
// projects together; see lastHourOf.
func (h *History) LastHour(ctx context.Context, resource string, now time.Time) (int64, error) {
	cur := now.Truncate(time.Hour)
	rows, err := h.Query(ctx, resource, cur.Add(-time.Hour), cur.Add(time.Hour))
	if err != nil {
		return 0, err
	}
	all := map[int64]int64{}
	for _, r := range rows {
		all[r.Hour.Unix()] += r.Consumed
	}
	return lastHourOf(all, now), nil
}

// lastHourOf is the current hour bucket plus the part of the previous bucket
// that still lies inside the last 60 minutes (the buckets cannot say when in
// the hour a call fell).
func lastHourOf(s map[int64]int64, now time.Time) int64 {
	cur := now.Truncate(time.Hour)
	rest := 1 - float64(now.Sub(cur))/float64(time.Hour)
	return s[cur.Unix()] + int64(float64(s[cur.Add(-time.Hour).Unix()])*rest)
}
