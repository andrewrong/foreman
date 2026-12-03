package integrate

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
)

// migrationClash turns two requirements taking the same migration number into
// the coder's job (D-235): after the default branch was merged in cleanly, a
// migration file this branch added whose number another file has is l1_fail,
// with the default tip in the session repo to merge. Without configured
// directories (pr.migration_dirs) nothing is checked.
func migrationClash(ctx context.Context, env Env, r Request, tip string) (string, *model.Event, error) {
	clashes, err := env.Integ.DuplicateMigrations(ctx, r.ReqID, r.MigrationDirs)
	if err != nil {
		return "", nil, fmt.Errorf("integrate: migration numbers: %w", err)
	}
	if len(clashes) == 0 {
		return tip, nil, nil
	}
	if r.SessionRepo != "" {
		if _, err := env.Integ.SessionDefault(ctx, r.SessionRepo); err != nil {
			return "", nil, fmt.Errorf("integrate: default ref for the session: %w", err)
		}
	}
	var lines []string
	for _, c := range clashes {
		lines = append(lines, fmt.Sprintf("%s has number %s, as does %s", c.Added, c.Number, strings.Join(c.Others, ", ")))
	}
	tail := "Duplicate migration number after merging the default branch: " + strings.Join(lines, "; ") + "\n" +
		"The default branch as it is now is in your repository as the ref " + wsintegrate.DefaultRef + "; there is no remote.\n" +
		"Run: git merge " + wsintegrate.DefaultRef + "\n" +
		"Then rename your new migration file(s) to the next free number after the highest one in the directory, update anything that refers to the old name, and commit (do not rebase). The default branch's migrations keep their numbers."
	return "", &model.Event{Name: model.EventL1Fail, PR: r.PR, Head: tip, FailingTests: []string{"migration-number-collision"}, LogTail: tail}, nil
}
