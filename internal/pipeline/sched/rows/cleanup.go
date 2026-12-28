package rows

import (
	"context"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// CleanUp runs the reconciler rows for dropped requirements (bpapply.CleanDropped)
// and for merged ones (bpapply.CleanMerged, D-179, at most limit per pass) with
// the Cleanup of the project each requirement belongs to; it reports whether it
// did anything. The refs of finished requirements go the same way (D-670);
// what was swept is remembered in tried.
func CleanUp(ctx context.Context, db *sqlite.DB, projectOf func(reqID string) *Project, logf func(string, ...any), tried map[string]int, limit int) bool {
	cleanerOf := func(reqID string) bpapply.Cleaner {
		if p := projectOf(reqID); p != nil && p.Cleanup != nil {
			return p.Cleanup
		}
		return nil
	}
	dropped := bpapply.CleanDropped(ctx, db, cleanerOf, logf)
	merged := bpapply.CleanMerged(ctx, db, cleanerOf, logf, limit)
	swept := bpapply.SweepRefs(ctx, db, cleanerOf, logf, tried, limit)
	return dropped || merged || swept
}
