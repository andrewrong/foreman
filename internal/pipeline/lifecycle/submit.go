package lifecycle

import (
	"context"
	"database/sql"
	"errors"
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
	return dr.submitProgram(ctx, project, "", d)
}

// SubmitBaseFix submits the bug requirement for the red base sha (RES-BASE,
// D-067): source nightly, kind bug (d.Spec.Bug is required), the sha recorded
// so the lease sets Demand.BaseFix. One requirement per sha: a second call for
// the same sha returns the stored requirement and writes nothing.
func (dr *Drafts) SubmitBaseFix(ctx context.Context, project, sha string, d model.Draft) (id string, problems []string, err error) {
	if sha == "" {
		return "", nil, fmt.Errorf("lifecycle: base fix needs the red sha")
	}
	return dr.submitProgram(ctx, project, sha, d)
}

func (dr *Drafts) submitProgram(ctx context.Context, project, baseSHA string, d model.Draft) (id string, problems []string, err error) {
	if !slices.Contains(dr.d.Names(), project) {
		return "", nil, fmt.Errorf("%w %q", ErrUnknownProject, project)
	}
	dr.programMu.Lock() // two program-made requirements never take the same number
	defer dr.programMu.Unlock()
	if baseSHA != "" {
		var have string
		err = dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
			e := tx.QueryRowContext(ctx, `SELECT id FROM requirements WHERE base_fix_sha = ? AND substr(id, 1, ?) = ? LIMIT 1`,
				baseSHA, len(project)+3, "R-"+project+"-").Scan(&have)
			if errors.Is(e, sql.ErrNoRows) {
				return nil
			}
			return e
		})
		if err != nil || have != "" {
			return have, nil, err
		}
	}
	if id, err = dr.nextReqID(ctx, project); err != nil {
		return "", nil, err
	}
	d.ReqID = id
	// The program's own drafts quote CI data and have no window to redo them:
	// only the fields that reach git are checked (D-459), not every text (D-649).
	env := dr.localEnv(d.ReqID)
	env.PrivacyCheck = nil
	problems, req, steps := validate.DraftFor(d, env)
	if len(problems) > 0 {
		return "", problems, nil
	}
	if baseSHA != "" {
		req.Kind, req.Source, req.BaseFixSHA = model.KindBug, model.SourceNightly, baseSHA
	}
	if err := dr.d.Engine.SubmitRequirement(ctx, dr.d.DB, req, steps); err != nil {
		return "", nil, err
	}
	return id, nil, nil
}
