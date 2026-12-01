package context

import (
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// ciTiming reads when the CI of a head was queued, started and ended from the
// workflow runs ReadL1 already has (D-186): no extra API call. Created is the
// earliest creation, Started the earliest run start, Ended the latest update
// of the runs. nil when GitHub gave no times.
func ciTiming(runs []ops.Run) *model.CITiming {
	var t model.CITiming
	for _, r := range runs {
		if !r.CreatedAt.IsZero() && (t.Created.IsZero() || r.CreatedAt.Before(t.Created)) {
			t.Created = r.CreatedAt
		}
		if !r.RunStartedAt.IsZero() && (t.Started.IsZero() || r.RunStartedAt.Before(t.Started)) {
			t.Started = r.RunStartedAt
		}
		if r.UpdatedAt.After(t.Ended) {
			t.Ended = r.UpdatedAt
		}
	}
	if t.Created.IsZero() || t.Started.IsZero() || t.Ended.Before(t.Started) {
		return nil
	}
	return &t
}
