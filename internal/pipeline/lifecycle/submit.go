package lifecycle

import (
	"context"
	"database/sql"
	"fmt"
	"slices"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// nextReqID is the next free R-<project>-<n>. The number is the digits after
// the prefix: "R-foo-1-3" belongs to project foo-1, not to foo.
func (dr *Drafts) nextReqID(ctx context.Context, project string) (string, error) {
	var n int
	prefix := "R-" + project + "-"
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(substr(id, ?) AS INTEGER)), 0) + 1 FROM requirements
			WHERE substr(id, 1, ?) = ? AND substr(id, ?) NOT GLOB '*[^0-9]*' AND length(id) > ?`,
			len(prefix)+1, len(prefix), prefix, len(prefix)+1, len(prefix)).Scan(&n)
	})
	return fmt.Sprintf("%s%d", prefix, n), err
}

// SubmitProgram submits a requirement the program itself made (D-105 2: a
// repair of failing tests on the default branch) through the same state path
// as the inbox and the intake: the draft is validated like an owner's draft,
// gets the next number of the project, and size s gets its single step. d.ReqID
// is ignored. A draft that fails validation comes back as problems with
// nothing stored.
func (dr *Drafts) SubmitProgram(ctx context.Context, project string, d model.Draft) (id string, problems []string, err error) {
	if !slices.Contains(dr.d.Names(), project) {
		return "", nil, fmt.Errorf("%w %q", ErrUnknownProject, project)
	}
	dr.programMu.Lock() // two program-made requirements never take the same number
	defer dr.programMu.Unlock()
	if id, err = dr.nextReqID(ctx, project); err != nil {
		return "", nil, err
	}
	d.ReqID = id
	problems, req, steps := validate.Draft(d)
	if len(problems) > 0 {
		return "", problems, nil
	}
	if err := dr.d.Engine.SubmitRequirement(ctx, dr.d.DB, req, steps); err != nil {
		return "", nil, err
	}
	return id, nil, nil
}
