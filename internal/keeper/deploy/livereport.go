package deploy

import (
	"context"
	"strings"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// historyLimit bounds the commits a deploy reports as contained in the
// deployed commit.
const historyLimit = 2000

// LiveFunc reports a good deploy of commit to foremand (D-331): history is the
// commits the deployed commit contains; the answer is the titles of the
// requirements that went live with it.
type LiveFunc func(ctx context.Context, repo, commit string, history []string) ([]string, error)

// liveText is the one notice of a good deploy: the deployed commit and the
// requirements it made live. A failed report never fails the deploy; the
// requirements stay "merged, not live" and foremand's alarm covers them.
func (d *Deployer) liveText(ctx context.Context, s *services.Service, sha string) string {
	text := "服务 " + s.Name + " 已上线 " + short(sha)
	if d.Live == nil {
		return text
	}
	out, err := git(ctx, d.workspaceDir(s.Repo), "rev-list", "-n", "2000", sha)
	if err != nil {
		return text
	}
	titles, err := d.Live(ctx, s.Repo, sha, strings.Fields(out))
	if err != nil || len(titles) == 0 {
		return text
	}
	return text + "\n本次上线的需求：\n- " + strings.Join(titles, "\n- ")
}

// migrationRan reports whether the migration really ran for sha (not skipped
// because no migration file changed): the schema has moved on, so a failed
// settle must not roll the code back under it (D-331).
func (d *Deployer) migrationRan(s *services.Service, sha string) bool {
	return d.ranMigration[s.Repo+"@"+sha]
}
