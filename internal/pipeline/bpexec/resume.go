package bpexec

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// resumeFaults gives every requirement that foreman's own failure handed off one
// automatic try with this release (D-368). The query leaves out the ones this
// release failed or has already tried, so a tick has nothing to do for them.
func (e *Exec) resumeFaults(ctx context.Context) error {
	if e.Life.Release == "" {
		return nil
	}
	ids, err := e.ids(ctx, `SELECT id FROM requirements WHERE flow = 'blueprint' AND json_extract(bp, '$.state') = 'handed_off'
		AND COALESCE(json_extract(bp, '$.fault'), '') <> '' AND COALESCE(json_extract(bp, '$.fault_release'), '') <> ?1
		AND NOT EXISTS (SELECT 1 FROM json_each(bp, '$.resumed_releases') WHERE value = ?1) ORDER BY id`, e.Life.Release)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range ids {
		if !e.Host.Serves(id) {
			continue
		}
		if _, err := e.Life.Apply(ctx, id, blueprint.Event{Name: "new_release"}); err != nil && !errors.Is(err, blueprint.ErrNotApplicable) {
			errs = append(errs, fmt.Errorf("bpexec: %s: %w", id, err))
		}
	}
	return errors.Join(errs...)
}

// ids is the requirement ids a query selects.
func (e *Exec) ids(ctx context.Context, query string, args ...any) (ids []string, err error) {
	err = e.DB.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, query, args...)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var id string
			if err := rs.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rs.Err()
	})
	return ids, err
}
