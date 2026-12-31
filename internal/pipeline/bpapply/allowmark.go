package bpapply

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The two answers to an allow-mark question (D-709). OptionMarkOK counts from
// the owner's own channels only.
const (
	OptionMarkOK   = "mark_ok"
	OptionMarkReal = "mark_real"
)

// markRealEvent gives the coder the question's lines: the finding that named
// them is replaced by this one.
func markRealEvent(ctx context.Context, tx *sql.Tx, askID string) (blueprint.Event, error) {
	var what string
	err := tx.QueryRowContext(ctx, `SELECT what FROM asks WHERE id = ?`, askID).Scan(&what)
	return blueprint.Event{Name: model.EventOwnerMarkReal, FailingTests: []string{"privguard"},
		LogTail: "The owner says the marked content below is real. Remove it and its allow mark from the files and from every commit of yours that holds it (rewrite them; a later commit that deletes the line does not).\n" + what}, err
}
