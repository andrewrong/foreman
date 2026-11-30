package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// AddTrackedRequirement creates a requirement of a tracking-only project from
// a title alone (D-124 ② `foreman req add`): the next R-<project>-<n>, kind
// chore, source owner, priority P2, status submitted, no steps, hold none.
// No session ever works on it: the project is not served by the scheduler.
// The spec is the minimum E-SPEC accepts; its one outcome is the rule that
// the tracked branch decides when the requirement is done.
func AddTrackedRequirement(ctx context.Context, db *sqlite.DB, project, title string) (string, error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" {
		return "", errors.New("title is empty")
	}
	var id string
	err := db.Write(ctx, func(tx *sql.Tx) error {
		prefix := "R-" + project + "-"
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(substr(id, ?) AS INTEGER)), 0) + 1 FROM requirements
			WHERE substr(id, 1, ?) = ? AND substr(id, ?) NOT GLOB '*[^0-9]*' AND length(id) > ?`,
			len(prefix)+1, len(prefix), prefix, len(prefix)+1, len(prefix)).Scan(&n); err != nil {
			return err
		}
		id = fmt.Sprintf("%s%d", prefix, n)
		r := model.Requirement{ID: id, Kind: model.KindChore, Source: model.SourceOwner, Priority: model.P2,
			SpecVersion: 1, Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: model.SizeS,
			Spec: model.Spec{Title: title, Goal: title, Change: []string{title}, Outcome: []model.Acceptance{{
				ID:           "A1",
				EARS:         "当被跟踪分支上出现带有本需求 Req trailer 的提交时，系统应当把本需求标为完成",
				Verify:       model.VerifyReading,
				VerifyDetail: "the git history of the tracked branch",
			}}}}
		if errs := validate.Requirement(r); len(errs) > 0 {
			return fmt.Errorf("requirement is not valid: %w", errs[0])
		}
		return insertRequirementTx(ctx, tx, r)
	})
	return id, err
}
