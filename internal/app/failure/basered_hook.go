package failure

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// BaseRedHook is the ops hook of one repository (RES-BASE, D-067): the first
// poll that sees a red base sha reads what failed (job names, log excerpt) and
// submits the P0 bug requirement for it, once per sha. An error (the scheduler
// is not up yet, the draft was rejected) makes ops call it again on the next poll.
func BaseRedHook(o *ops.Ops, repo ops.Repo, project string, drafts func() *lifecycle.Drafts) ops.BaseRedFunc {
	return func(ctx context.Context, call ops.Call, red ops.BaseRed) error {
		d := drafts()
		if d == nil {
			return fmt.Errorf("base red %s: scheduler not ready", red.SHA)
		}
		rep := ctxmd.BaseFailureReport(ctx, o, repo, call, red)
		_, problems, err := d.SubmitBaseFix(ctx, project, red.SHA, BaseRedDraft(red.SHA, rep.Workflows, rep.Jobs, rep.LogTail))
		if err == nil && len(problems) > 0 {
			err = fmt.Errorf("base red %s: draft rejected: %s", red.SHA, strings.Join(problems, "; "))
		}
		return err
	}
}
