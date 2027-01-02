// Package integrate runs the waiting(ci) reconciler action of integrate
// steps (state-machine reconciler: "push 需求分支；按 head 分支查找或创建 PR；
// 轮询 L1"). Every call is idempotent: the push is a plain fast-forward of
// the same branch, the PR is found by its head branch name, the poll only
// reads. Events are values; the caller calls state.Transition (MD-7).
package integrate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/workspace/git"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

// Env is what the stage needs.
type Env struct {
	Integ *wsintegrate.Dir
	Ops   *ops.Ops
	Repo  ops.Repo
	// Check turns the PR title and body into privguard.Checked (P2 plus the
	// owner's terms list, D-126 2). Nil, or an error from it, sends no PR text.
	Check privguard.Checker
	// Mirror, if set, lets the stage merge the default branch into the
	// requirement branch before the first send (D-154); nil skips it.
	Mirror interface {
		Update(ctx context.Context) error
	}
	// BodyCheck runs the project's pr.body_check command (D-165) on the head
	// and the body about to be sent. Nil with a configured command is a wiring
	// error, never a pass.
	BodyCheck func(ctx context.Context, argv []string, head, body string) (ctxmd.BodyCheckResult, error)
	// Derived, if set, remembers the pr.body_derive output per head and
	// command (D-258); nil runs the command on every body composition.
	Derived *DeriveCache
	// Log gets the dropped coder lines (D-258); nil logs nothing.
	Log *slog.Logger
}

// Request is one reconcile of a waiting(ci) integrate step.
type Request struct {
	ReqID, Title, Body string
	// BodyAppend is pr.body_append; the PR body is ComposeBody(Body, BodyAppend,
	// the PR-Body trailers of the requirement's commits) (D-137).
	BodyAppend string
	// BodyMustMatch is pr.body_must_match: the body is checked against it before a
	// PR is created or its body updated (D-101, D-137); a miss sends nothing and
	// ends in l1_fail.
	BodyMustMatch []string
	// BodyCheck is pr.body_check (D-165): a command run on the body before a PR
	// is opened or its body updated. A failing body holds the requirement for
	// the owner (needs_action); no model is dispatched.
	BodyCheck []string
	// BodyDerive is pr.body_derive (D-258): a command whose output lines are
	// derived from the diff and replace the coder's PR-Body lines of the same
	// prefix.
	BodyDerive []string
	// MigrationDirs is pr.migration_dirs (D-235): see migrationClash.
	MigrationDirs []string
	// SessionRepo is where a conflict with the default branch hands the coder
	// the base ref (D-150, D-154); empty skips that.
	SessionRepo string
	PR          int // known PR number from the pull_requests row, 0 if none yet
	Priority    gate.Priority
	Caller      gate.Caller
	// DeadlinePassed is set when the step's 35m ci deadline has passed: only
	// then do "still running" and "quota wait" become ci_progress / lease_wait
	// events (state-machine dims.counters.ci_extensions).
	DeadlinePassed bool
	// Reruns is E-PR.l1_reruns (head sha -> count); MarkRerun records one
	// before it is issued (see ctxmd.L1Request).
	Reruns    map[string]int
	MarkRerun func(ctx context.Context, head string) error
	// RerunAt, ReworkedAt and Now: see ctxmd.L1Request (D-646); RerunAt is per head.
	RerunAt         map[string]time.Time
	ReworkedAt, Now time.Time
	// PushedHead is the head of the last successful push (D-119 2): the
	// branch is pushed only when its head differs. PollDue says GitHub may be
	// polled now (D-119 1); when false the call makes no GitHub request.
	PushedHead string
	PollDue    bool
	// CIJobs are the CI jobs named by the requirement's verify=ci acceptance items
	// (D-296): L1 passes only when each concluded success on the head.
	CIJobs []string
}

// Result is what the call learned. PR and Head are facts for the
// pull_requests row; Event is nil while L1 is still running.
type Result struct {
	PR     int
	Head   string
	Event  *model.Event
	Pushed bool // the branch was pushed this call
	Polled bool // GitHub was asked about the PR this call
	// Opened is when GitHub created the pull request this call created; zero
	// when it only found or updated one (D-186).
	Opened time.Time
}

// Run pushes, finds or creates the PR and polls L1 once.
func Run(ctx context.Context, env Env, r Request) (Result, error) {
	branch, err := git.RequirementBranch(r.ReqID)
	if err != nil {
		return Result{}, err
	}
	head, err := env.Integ.BranchSHA(ctx, r.ReqID)
	if err != nil {
		return Result{}, err
	}
	res := Result{PR: r.PR, Head: head}
	if head != r.PushedHead { // D-119 2: an unchanged head needs no push and no ls-remote
		tip, ev, err := publish(ctx, env, r, head)
		if err != nil {
			return Result{}, err
		}
		if ev != nil {
			res.Event = ev
			return res, nil
		}
		head, res.Head, res.Pushed = tip, tip, true
	}
	if !r.PollDue {
		return res, nil
	}
	res.Polled = true
	call := ops.Call{Priority: r.Priority, Caller: r.Caller}

	watch := map[int]bool{}
	if r.PR > 0 {
		watch[r.PR] = true
	}
	poll, err := env.Ops.Poll(ctx, call, ops.PollInput{Repo: env.Repo, BaseBranch: env.Integ.Default, Active: true, Watch: watch})
	if err != nil {
		return res, quotaOrError(err, r, &res)
	}
	var pr *ops.PR
	for i := range poll.Open {
		if poll.Open[i].Head.Ref == branch {
			pr = &poll.Open[i]
		}
	}
	text, err := composedBody(ctx, env, r, head)
	if err != nil {
		return res, err
	}
	body, probs, err := checkedBody(env, r.ReqID, text, r.BodyMustMatch)
	if err != nil {
		return res, err
	}
	if len(probs) > 0 {
		act := "opened"
		if pr != nil {
			act = "updated"
		}
		res.Event = &model.Event{Name: model.EventL1Fail, Head: head, FailingTests: []string{"pr.body_must_match"},
			LogTail: "pull request not " + act + ": " + strings.Join(probs, "; ")}
		return res, nil
	}
	if err := bodyCheck(ctx, env, r, pr, head, body.String()); err != nil {
		return res, err
	}
	if pr == nil && r.PR > 0 { // it was open before: a human closed or merged it
		return res, gonePR(ctx, env, call, r, head, &res)
	}
	if pr == nil {
		return res, openPR(ctx, env, r, call, branch, body, &res)
	}
	res.PR = pr.Number
	if err := refreshBody(ctx, env, call, pr, body); err != nil {
		return res, quotaOrError(err, r, &res)
	}
	detail, ok := poll.Details[pr.Number]
	if err := adoptForeign(ctx, env, r.ReqID, detail.PR.Head.SHA, &res); err != nil {
		return res, err
	}
	head = res.Head
	if !ok || detail.PR.Head.SHA != head {
		return res, pending(r, &res) // GitHub has not seen our head yet
	}
	if ev, err := prConflict(ctx, env, r, detail.PR, head); err != nil || ev != nil { // D-362 4
		res.Event = ev
		return res, err
	}
	l1, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: env.Ops, Repo: env.Repo}, ctxmd.L1Request{Head: head, PR: pr.Number, Call: call, Checks: detail.Checks, BaseRun: poll.BaseRun,
		Reruns: r.Reruns[head], MarkRerun: r.MarkRerun, RerunAt: r.RerunAt[head], QuotaRerunAt: r.RerunAt[ctxmd.QuotaRerunKey(head)], ReworkedAt: r.ReworkedAt, Now: r.Now, DeadlinePassed: r.DeadlinePassed, CIJobs: r.CIJobs})
	if err != nil {
		return res, quotaOrError(err, r, &res)
	}
	res.Event = l1.Event
	return res, nil
}

// openPR creates the pull request for the requirement branch; L1 starts now and the next poll reads it.
func openPR(ctx context.Context, env Env, r Request, call ops.Call, branch string, body privguard.Checked, res *Result) error {
	title, _, err := privguard.CheckText(leaks.Field(env.Check, r.ReqID, "title"), r.Title)
	if err != nil {
		return textErr("拉取请求的标题", "请检查需求标题", err)
	}
	created, err := env.Ops.PRCreate(ctx, call, env.Repo, ops.NewPR{Title: title, Head: branch, Base: env.Integ.Default, Body: body})
	if err != nil {
		return createRefused(err, r, res)
	}
	res.PR, res.Opened = created.Number, created.CreatedAt
	return nil
}

// publish sends a changed requirement branch: first the default branch is
// merged into it when it moved on (D-154), then it is pushed. The event is a
// conflict with the default branch or a refused push.
func publish(ctx context.Context, env Env, r Request, head string) (string, *model.Event, error) {
	if r.PR > 0 || r.PushedHead != "" { // on GitHub already (D-333): its tip is the base of any local work
		tip, err := adoptPublished(ctx, env, r.ReqID, head)
		if err != nil {
			return "", nil, err
		}
		head = tip
	}
	if env.Mirror != nil {
		tip, ev, err := syncBranch(ctx, env, r)
		if err != nil || ev != nil {
			return "", ev, err
		}
		head = tip
	}
	updateBodyBeforePush(ctx, env, r, head) // the new body first, then the push that triggers CI
	return pushBranch(ctx, env, r, head)
}

// pushBranch pushes the requirement branch and returns the head the Run goes on from. A push the
// privacy guard refused is the l1_fail event instead: nothing was pushed, and the findings go back
// as a check failure (S31/S32) so the coder fixes them; they carry no matched text.
func pushBranch(ctx context.Context, env Env, r Request, head string) (string, *model.Event, error) {
	err := env.Integ.Push(ctx, r.ReqID)
	if err == nil {
		return head, nil, nil
	}
	var refused *privguard.Refusal
	if errors.As(err, &refused) {
		return head, pushRefused(head, r.PR, refused), nil
	}
	var unsent *wsintegrate.GuardError
	if errors.As(err, &unsent) { // the scan could not run: its words are not GitHub's (D-738)
		return "", nil, err
	}
	tip, serr := syncAfterRefusedPush(ctx, env, r.ReqID, head, err)
	return tip, nil, serr
}

// syncAfterRefusedPush settles a push that failed (D-151): it may have lost a race with a
// change made to the remote branch outside foreman. It fetches; when the remote tip is a
// descendant of the local one, the local branch is fast-forwarded to it and the Run goes on
// from that head (nothing needs pushing); when the two have diverged the owner has to look
// (foreman never force-pushes); when nothing newer is on the remote, the push failed for
// another reason and its error stands.
func syncAfterRefusedPush(ctx context.Context, env Env, reqID, local string, pushErr error) (string, error) {
	tip, err := env.Integ.AdoptRemote(ctx, reqID)
	switch {
	case errors.Is(err, wsintegrate.ErrDiverged):
		return "", ctxmd.DivergedHandoff(reqID, err)
	case err != nil || tip == local:
		if pushNeedsHuman(pushErr) {
			return "", model.NeedsAction("GitHub 拒绝了推送（分支保护、仓库规则、钩子或凭据）；foreman 不会绕过它，请检查 foreman/"+reqID+" 分支的规则与 token 权限，处理好之后用 foreman resume 继续",
				fmt.Errorf("integrate: push refused: %w", pushErr))
		}
		return "", fmt.Errorf("integrate: push: %w", pushErr)
	}
	return tip, nil
}

// adoptPublished brings the local requirement branch to the remote tip before the base merge
// and the push (D-333): GitHub's update-branch, or a person, may have added commits there, and
// local work built beside them only ends in a refused push. A different history (genuine
// divergence) is the same hand-off as after a refused push. Any other failure (the remote
// branch was deleted, the network is down) leaves the branch alone: the push that follows
// settles it, and syncAfterRefusedPush reports what it cannot.
func adoptPublished(ctx context.Context, env Env, reqID, head string) (string, error) {
	tip, err := env.Integ.AdoptRemote(ctx, reqID)
	switch {
	case errors.Is(err, wsintegrate.ErrDiverged):
		return "", ctxmd.DivergedHandoff(reqID, err)
	case err != nil:
		if env.Log != nil {
			env.Log.Warn("adopt the remote requirement branch failed; going on with the local one", "req", reqID, "err", err)
		}
		return head, nil
	}
	return tip, nil
}

// refreshBody updates a changed pull request body (D-137 4): the re-run CI reads
// the new one; GitHub stores the cut text (D-196).
func refreshBody(ctx context.Context, env Env, call ops.Call, pr *ops.PR, body privguard.Checked) error {
	if SameBody(pr.Body, ops.LimitBody(body.String())) {
		return nil
	}
	return env.Ops.PRBodyUpdate(ctx, call, env.Repo, pr.Number, body)
}

// adoptForeign takes the remote tip of a pushed branch whose pull request shows
// another head (D-741): commits added on top are the new head, lost commits are
// a hand-off. Right after a push the pull request only lags. A fetch that fails
// changes nothing, and the next poll looks again.
func adoptForeign(ctx context.Context, env Env, reqID, prHead string, res *Result) error {
	if prHead == "" || prHead == res.Head || res.Pushed {
		return nil
	}
	tip, err := env.Integ.AdoptPushed(ctx, reqID)
	switch {
	case errors.Is(err, wsintegrate.ErrDiverged):
		return ctxmd.DivergedHandoff(reqID, err)
	case err != nil:
		if env.Log != nil {
			env.Log.Warn("fetch the remote requirement branch failed", "req", reqID, "err", err)
		}
	case tip != res.Head:
		res.Head, res.Pushed = tip, true
	}
	return nil
}

// checkedBody makes body privguard.Checked and matches the checked text against
// the required lines: a line the redaction replaced no longer matches, and that
// fails the check.
func checkedBody(env Env, reqID, text string, mustMatch []string) (privguard.Checked, []string, error) {
	body, _, err := privguard.CheckText(leaks.Field(env.Check, reqID, "body"), text)
	if err != nil {
		return body, nil, textErr("拉取请求的正文", "请检查需求目标文字与检查器配置", err)
	}
	probs, err := BodyProblems(body.String(), mustMatch)
	if err != nil {
		err = model.NeedsAction("项目配置 pr.body_must_match 里有无法编译的正则；请修正配置", err)
	}
	return body, probs, err
}

// textErr is the error of a text that is not sent: only a finding needs a person;
// a scanner or a word list that fails is retried like any other fault.
func textErr(field, fix string, err error) error {
	err = fmt.Errorf("pull request text not sent: %w", err)
	var refused *privguard.Refusal
	if errors.As(err, &refused) {
		return model.NeedsAction(field+leaks.Where(refused.Findings)+"没有通过隐私检查（owner 词表或隐私规则）；"+fix, err)
	}
	return err
}

// pushRefused is the l1_fail event of a refused push (D-126 1, D-131 2): one
// line per finding and no matched text.
func pushRefused(head string, pr int, r *privguard.Refusal) *model.Event {
	return &model.Event{Name: model.EventL1Fail, PR: pr, Head: head, FailingTests: []string{"privguard"}, LogTail: leaks.Report(r, "push")}
}

// pending is "GitHub has not seen the head yet": no check run exists, so at
// the deadline it is the same as "no run found" (ACR-24, S33).
func pending(r Request, res *Result) error {
	if r.DeadlinePassed {
		res.Event = &model.Event{Name: model.EventDeadlinePassed, PR: res.PR, Head: res.Head,
			Detail: "CI never started: GitHub has not seen the head"}
	}
	return nil
}

// quotaOrError maps a gate wait or a GitHub rate limit to lease_wait (only at
// the deadline, S37); every other error is returned.
//
// A refused credential (401/403 that is no rate limit) or a missing repository
// or PR (404) cannot clear by waiting: they go to the owner (D-196).
func quotaOrError(err error, r Request, res *Result) error {
	var w ops.Waiting
	var rl client.RateLimited
	var sl client.SecondaryLimited
	var ua client.Unauthorized
	var nf client.NotFound
	switch {
	case errors.As(err, &w) || errors.As(err, &rl) || errors.As(err, &sl):
		if r.DeadlinePassed {
			res.Event = &model.Event{Name: model.EventLeaseWait, PR: res.PR}
		}
		return nil
	case errors.As(err, &ua):
		return model.NeedsAction("GitHub 拒绝了 foreman 的凭据（401/403，不是限流）；请检查 token 是否过期或缺少权限，处理好之后用 foreman resume 继续", err)
	case errors.As(err, &nf):
		return model.NeedsAction("GitHub 找不到仓库或 pull request（404）；请确认仓库存在、token 有权访问，处理好之后用 foreman resume 继续", err)
	}
	return err
}

// createRefused settles a 422 on pull request creation: a PR for this branch
// already exists (the next poll finds it, nothing to do), or the branch has no
// commit over the default branch (the owner decides); other answers stand.
func createRefused(err error, r Request, res *Result) error {
	var u client.Unprocessable
	if errors.As(err, &u) {
		m := strings.ToLower(u.Message)
		switch {
		case strings.Contains(m, "already exists"):
			return nil
		case strings.Contains(m, "no commits between"):
			return model.NeedsAction("需求分支相对默认分支没有新提交，GitHub 不允许开 pull request；请确认需求是否已经完成或被合并，处理好之后用 foreman resume 继续", err)
		}
	}
	return quotaOrError(err, r, res)
}

// gonePR settles the PR the requirement was waiting on when it is no longer
// open (D-196). Merged by a person at a head that holds all our work (equal
// to, or containing, the local tip): l1_pass goes on and the merge step
// finishes it through its already-merged path. Merged at another head, or
// closed unmerged: the owner decides; no second PR is opened.
func gonePR(ctx context.Context, env Env, call ops.Call, r Request, head string, res *Result) error {
	n := r.PR
	p, err := env.Ops.PRGet(ctx, call, env.Repo, n)
	if err != nil {
		return err
	}
	if p.Merged {
		if env.Integ.MergedCoversOurs(ctx, r.ReqID, head, p.Head.SHA) {
			res.Event = &model.Event{Name: model.EventL1Pass, Head: head, PR: n}
			return nil
		}
		short := func(s string) string { return s[:min(len(s), 8)] }
		return model.NeedsAction(fmt.Sprintf("pull request #%d 已被人工合并，但合并的提交（%s）不包含 foreman 当前的提交（%s）；foreman 不会再开新的 PR。请确认主分支内容后处理这个需求（取消或重新提需求）", n, short(p.Head.SHA), short(head)),
			fmt.Errorf("integrate: PR %d was merged outside foreman at head %s, foreman has %s", n, p.Head.SHA, head))
	}
	return model.NeedsAction(fmt.Sprintf("pull request #%d 被人工关闭且没有合并，foreman 不会再开新的 PR；需要继续的话请重开它，处理好之后用 foreman resume 继续", n),
		fmt.Errorf("integrate: PR %d was closed outside foreman", n))
}

// pushNeedsHuman reports a push error text that retrying cannot clear:
// branch protection or rule refusals (GH006, GH013), a hook, a refused credential.
func pushNeedsHuman(err error) bool {
	m := strings.ToLower(err.Error())
	for _, k := range []string{"gh006", "gh013", "protected branch", "hook declined", "authentication failed", "permission to", "could not read username", "repository not found", "permission denied"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}
