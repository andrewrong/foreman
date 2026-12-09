package integrate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
)

// prConflict is merge_conflict for a pull request GitHub reports as not
// mergeable while CI runs (D-362 4): the default branch moved under it. The
// forge flag only says that; the conflicting files and the instruction come
// from a local merge of the refreshed default branch, so a stale or wrong
// flag (a clean local merge) is no conflict and the stage keeps waiting.
func prConflict(ctx context.Context, env Env, r Request, pr ops.PR, head string) (*model.Event, error) {
	if pr.Mergeable == nil || *pr.Mergeable { // nil: GitHub has not computed it yet
		return nil, nil
	}
	if env.Mirror != nil {
		if err := env.Mirror.Update(ctx); err != nil {
			return nil, fmt.Errorf("integrate: update mirror: %w", err)
		}
		if err := env.Integ.SyncFromMirror(ctx); err != nil {
			return nil, fmt.Errorf("integrate: sync from mirror: %w", err)
		}
	}
	_, err := env.Integ.MergeBaseInto(ctx, head, "pull request")
	var ce *wsintegrate.ConflictError
	if !errors.As(err, &ce) {
		return nil, nil
	}
	if r.SessionRepo != "" { // the tip the coder merges (D-197)
		if _, err := env.Integ.SessionDefault(ctx, r.SessionRepo); err != nil {
			return nil, fmt.Errorf("integrate: default ref for the session: %w", err)
		}
	}
	return &model.Event{Name: model.EventMergeConflict, PR: pr.Number, Head: head, Conflict: true,
		FailingTests: []string{"base-merge conflict"},
		Detail:       "GitHub reports the pull request as not mergeable; real content conflict with the default branch in: " + strings.Join(ce.Files, ", "),
		LogTail:      wsintegrate.DefaultConflictTail(ce.Files)}, nil
}
