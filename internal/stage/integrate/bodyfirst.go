package integrate

import (
	"context"

	"github.com/andrewrong/foreman/internal/forge/ops"
)

// updateBodyBeforePush brings the body of the requirement's open PR up to date
// before the branch is pushed, so that CI runs and reviewers triggered by the
// push never see the stale body. It is best effort: when the body cannot be
// computed or sent here (no known PR, privacy or must-match problem, GitHub
// error), the post-push path of Run reports or retries it.
func updateBodyBeforePush(ctx context.Context, env Env, r Request, head string) {
	if r.PR <= 0 {
		return
	}
	lines, err := env.Integ.PRBodyLines(ctx, r.ReqID)
	if err != nil {
		return
	}
	body, probs, err := checkedBody(env, ComposeBody(r.Body, r.BodyAppend, lines), r.BodyMustMatch)
	if err != nil || len(probs) > 0 {
		return
	}
	call := ops.Call{Priority: r.Priority, Caller: r.Caller}
	pr, err := env.Ops.PRGet(ctx, call, env.Repo, r.PR)
	if err != nil || pr.State != "open" || SameBody(pr.Body, ops.LimitBody(body.String())) {
		return
	}
	if bodyCheck(ctx, env, r, &pr, head, body.String()) != nil {
		return // the post-push path holds with the check's own message
	}
	_ = env.Ops.PRBodyUpdate(ctx, call, env.Repo, r.PR, body)
}
