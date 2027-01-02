// Package merge runs the running(merge) reconciler action (state-machine
// reconciler): bring the pull request up to date with the default branch,
// wait for L1 on the new head, check the guardrails (S47) and merge with the
// head sha pinned. The merge slot and base-health lease were taken by the
// scheduler at dispatch (S08) and are held by it until this returns an event
// that leaves the state. The result is an event value (MD-7).
package merge

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
	"github.com/andrewrong/privguard"
)

// Method is the GitHub merge method. D-042 fixes one PR per requirement but
// not the method; squash gives the default branch one commit per requirement.
const Method = "squash"

// Env is what the stage needs. Integ and Mirror are the local views used to
// decide "is the PR behind the base" and "which files did each side change"
// without asking GitHub.
type Env struct {
	Ops    *ops.Ops
	Repo   ops.Repo
	Integ  *wsintegrate.Dir
	Mirror *session.Mirror
	// Guardrails is the project's path list (spec/guardrails.yaml, D-063).
	Guardrails []model.Guardrail
	// CoAuthor (session_git.name and email) is credited in a Co-authored-by
	// line at the end of the squash commit message (D-094 1); empty adds none.
	CoAuthor wsgit.Identity
	// Check turns the squash commit message into privguard.Checked (D-126 5);
	// without it, or when it fails, nothing is merged.
	Check ops.Checker
	// Gate checks what merging head would publish (D-740); without it, or when
	// it fails, nothing is merged.
	Gate func(ctx context.Context, reqID, head string) error
}

// Request is one merge attempt.
type Request struct {
	ReqID    string
	PR       int
	Head     string // head sha foreman last knew (E-PR.head_sha)
	Priority gate.Priority
	Caller   gate.Caller
	// LastReviewed is E-PR.last_reviewed_sha: the head a reviewer (or the
	// single-step shortcut, S29) last accepted.
	LastReviewed string
	// GuardrailApproved is E-PR.guardrail_approved_sha (H21).
	GuardrailApproved string
	// Reruns, MarkRerun: the L1 rerun bookkeeping of E-PR.l1_reruns (head sha
	// -> count).
	Reruns    map[string]int
	MarkRerun func(ctx context.Context, head string) error
	// DeadlinePassed: only then do waiting for L1 or for quota become
	// ci_progress / lease_wait (S48, S45).
	DeadlinePassed bool
	// CIJobs are the CI jobs named by verify=ci acceptance items (D-296): each must
	// have concluded success on the head being merged.
	CIJobs []string
	// Unproven says why suites left to CI are no longer proven at head; ""
	// or nil: they are (D-732).
	Unproven func(ctx context.Context, head string) (string, error)
	// Claim is asked right before the merge request goes out: false means the
	// requirement no longer waits for its merge (D-720). nil always merges.
	Claim func(ctx context.Context) (bool, error)
}

// Result carries what the call learned. Head is the PR head GitHub reports
// now; the caller stores it in E-PR (it changes after update-branch, and the
// merge and S43's last_reviewed_sha use it).
type Result struct {
	Event *model.Event
	Head  string
	// Warnings are failures that do not stop the requirement: a remote branch
	// that could not be deleted after the merge (D-094 2). The caller logs them.
	Warnings []string
	// Open: GitHub showed the pull request open and unmerged, so an earlier
	// merge request did not merge it (D-720).
	Open bool
}

// Run advances the merge path of the pull request by one step:
//
//  1. already merged: merged (idempotent);
//  2. the PR is behind the default branch: update-branch, then wait;
//  3. the head changed since it was last reviewed and base changes since then
//     touch files of the PR: needs_rereview (S46); disjoint changes only need
//     L1 on the new head, which step 4 waits for (ACR-02);
//  4. L1 must pass on the head being merged; transient failures are rerun
//     once, a real failure is l1_fail (S60);
//  5. the real diff matches a guardrail the owner has not approved for this
//     head: guardrail_hit (S47);
//  6. merge with the head pinned.
//
// A nil event means "nothing to report yet"; the scheduler keeps the lease and
// tries again.
func Run(ctx context.Context, env Env, r Request) (Result, error) {
	call := ops.Call{Priority: r.Priority, Caller: r.Caller}
	pr, err := env.Ops.PRGet(ctx, call, env.Repo, r.PR)
	if err != nil {
		ev, err := waitOrError(err, r)
		return Result{Event: ev, Head: r.Head}, err
	}
	res := Result{Head: pr.Head.SHA}
	if pr.Merged {
		if err := mergedHeadKnown(ctx, env, r.ReqID, r.PR, r.Head, pr.Head.SHA); err != nil {
			return res, err
		}
		res.Event = &model.Event{Name: model.EventMerged, PR: r.PR, Head: cmp.Or(pr.MergeSHA, r.Head)}
		res.Warnings = cleanUp(ctx, env, call, pr.Head.Ref)
		return res, nil
	}
	if pr.State != "open" {
		return res, model.NeedsAction("合并时发现 pull request 已被关闭且没有合并；请确认是否被手动关闭，需要的话重开，处理好之后用 foreman resume 继续",
			fmt.Errorf("merge: PR %d is %s and not merged", r.PR, pr.State))
	}
	res.Open = true
	ev, ok, err := guarded(ctx, env, r, call, pr)
	if err != nil {
		res.Event, err = waitOrError(err, r)
		return res, err
	}
	if !ok {
		res.Event = ev
		return res, nil
	}
	res.Event, err = merge(ctx, env, call, r, pr.Head.SHA)
	if err == nil && res.Event != nil && res.Event.Name == model.EventMerged {
		res.Warnings = cleanUp(ctx, env, call, pr.Head.Ref)
	}
	return res, err
}

// mergedHeadKnown settles a PR that is already merged (D-196): when the head GitHub merged is
// the one foreman knows (the recorded head, or the local tip of the requirement branch), the
// merge step is done, the same as after foreman's own merge; when a person merged another head,
// work foreman has may not be on the default branch, so the owner decides.
func mergedHeadKnown(ctx context.Context, env Env, reqID string, pr int, known, merged string) error {
	if known == "" || merged == "" || merged == known {
		return nil
	}
	if env.Integ != nil && env.Integ.MergedCoversOurs(ctx, reqID, known, merged) {
		return nil
	}
	return model.NeedsAction("pull request 已被人手动合并，但合并的提交（"+short(merged)+"）不是 foreman 当前的提交（"+short(known)+"）；"+
		"foreman 的最新改动可能没有进入主分支。请确认主分支内容后用 foreman resume 继续，或取消该需求",
		fmt.Errorf("merge: PR %d was merged by a person at head %s, foreman has %s", pr, merged, known))
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	return sha
}

// cleanUp deletes the requirement's remote branch after the merge (OP-14,
// D-094 2). A failure, including a branch that is already gone or a Gate that
// asks to wait, is returned as a warning: the requirement is done either way.
func cleanUp(ctx context.Context, env Env, call ops.Call, branch string) []string {
	if branch == "" {
		return nil
	}
	if err := env.Ops.RefDelete(ctx, call, env.Repo, branch); err != nil {
		return []string{fmt.Sprintf("merge: delete remote branch %s: %v", branch, err)}
	}
	return nil
}

// squashMessage is the body of the squash commit: it ends with the
// Co-authored-by line of the session identity (D-094 1).
func squashMessage(env Env, reqID string) string {
	if env.CoAuthor.Name == "" || env.CoAuthor.Email == "" {
		return ""
	}
	return fmt.Sprintf("Requirement %s\n\nCo-authored-by: %s <%s>", reqID, env.CoAuthor.Name, env.CoAuthor.Email)
}

// guarded runs steps 2 to 5. ok means every guard passed and the PR may be
// merged; otherwise the event (possibly nil) is what to report.
func guarded(ctx context.Context, env Env, r Request, call ops.Call, pr ops.PR) (ev *model.Event, ok bool, err error) {
	head := pr.Head.SHA
	if err := syncLocal(ctx, env, r.ReqID, head); err != nil {
		return nil, false, err
	}
	behind, err := env.Integ.BehindBase(ctx, head)
	if err != nil {
		return nil, false, err
	}
	if behind {
		if _, err := env.Ops.PRUpdateBranch(ctx, call, env.Repo, r.PR, head); err != nil {
			var c client.Conflict
			if errors.As(err, &c) {
				return conflictEvent(ctx, env, r.PR, head, c.Message), false, nil
			}
			return nil, false, err
		}
		return nil, false, nil // GitHub moves the head asynchronously: look again next Tick
	}
	if ev, err := rereview(ctx, env, r, head); err != nil || ev != nil {
		return ev, false, err
	}
	if r.Unproven != nil { // D-732: do not merge on the job name alone
		why, err := r.Unproven(ctx, head)
		if err != nil || why != "" {
			return &model.Event{Name: model.EventSuiteUnproven, PR: r.PR, Head: head, Detail: why}, false, err
		}
	}
	if ev, ok, err := l1(ctx, env, r, call, head); err != nil || !ok {
		return ev, false, err
	}
	files, err := env.Integ.PRFiles(ctx, head)
	if err != nil {
		return nil, false, err
	}
	if hits := model.Hits(env.Guardrails, files); len(hits) > 0 && r.GuardrailApproved != head {
		return &model.Event{Name: model.EventGuardrailHit, PR: r.PR, Head: head,
			Detail: "the diff touches guardrail paths: " + strings.Join(hits, ", ")}, false, nil
	}
	return nil, true, nil
}

// syncLocal refreshes the local views of both sides: the default branch
// (Mirror.Update, then SyncFromMirror, the order T10a requires) and, when
// GitHub's head is not what foreman has locally (update-branch added a merge
// commit), the requirement branch.
func syncLocal(ctx context.Context, env Env, reqID, head string) error {
	if err := env.Mirror.Update(ctx); err != nil {
		return err
	}
	if err := env.Integ.SyncFromMirror(ctx); err != nil {
		return err
	}
	local, err := env.Integ.BranchSHA(ctx, reqID)
	if err != nil {
		return err
	}
	if local == head {
		return nil
	}
	_, err = env.Integ.AdoptPushed(ctx, reqID)
	if errors.Is(err, wsintegrate.ErrDiverged) {
		return ctxmd.DivergedHandoff(reqID, err)
	}
	return err
}

// rereview is S46: the head moved since the last review and the default
// branch changed files the PR also changes.
func rereview(ctx context.Context, env Env, r Request, head string) (*model.Event, error) {
	if r.LastReviewed == "" || r.LastReviewed == head {
		return nil, nil
	}
	base, err := env.Integ.BaseFilesSince(ctx, r.LastReviewed)
	if err != nil {
		return nil, err
	}
	mine, err := env.Integ.PRFiles(ctx, r.LastReviewed)
	if err != nil {
		return nil, err
	}
	common := slices.DeleteFunc(slices.Clone(mine), func(f string) bool { return !slices.Contains(base, f) })
	if len(common) == 0 {
		return nil, nil
	}
	return &model.Event{Name: model.EventNeedsRereview, PR: r.PR, Head: head,
		Detail: "base changed files of the PR since the last review: " + strings.Join(common, ", ")}, nil
}

// l1 reads L1 on the head. ok is true only on a pass.
func l1(ctx context.Context, env Env, r Request, call ops.Call, head string) (*model.Event, bool, error) {
	poll, err := env.Ops.Poll(ctx, call, ops.PollInput{Repo: env.Repo, BaseBranch: env.Integ.Default, Active: true,
		Watch: map[int]bool{r.PR: true}})
	if err != nil {
		return nil, false, err
	}
	detail, ok := poll.Details[r.PR]
	if !ok || detail.PR.Head.SHA != head {
		return pendingAtDeadline(r), false, nil
	}
	got, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: env.Ops, Repo: env.Repo}, ctxmd.L1Request{
		Head: head, PR: r.PR, Call: call, Checks: detail.Checks, BaseRun: poll.BaseRun, Reruns: r.Reruns[head],
		MarkRerun: r.MarkRerun, DeadlinePassed: r.DeadlinePassed, CIJobs: r.CIJobs})
	if err != nil {
		return nil, false, err
	}
	switch got.State {
	case ctxmd.L1Pass:
		return nil, true, nil
	case ctxmd.L1Fail:
		return got.Event, false, nil
	case ctxmd.L1Pending:
		return pendingAtDeadline(r), false, nil
	}
	return nil, false, nil // rerun requested
}

// pendingAtDeadline: waiting for L1 in running(merge) has one row, ci_progress
// (S48), whatever the reason; it is sent at the deadline only.
func pendingAtDeadline(r Request) *model.Event {
	if !r.DeadlinePassed {
		return nil
	}
	return &model.Event{Name: model.EventCIProgress, PR: r.PR}
}

// Merge performs the merge call alone: the head sha is pinned, a merged PR
// is reported as merged again, GitHub's 409/405 is merge_conflict and a gate
// wait is a nil event.
func Merge(ctx context.Context, env Env, call ops.Call, pr int, head string) (*model.Event, error) {
	p, err := env.Ops.PRGet(ctx, call, env.Repo, pr)
	if err != nil {
		return waitOrError(err, Request{})
	}
	if p.Merged {
		if err := mergedHeadKnown(ctx, env, "", pr, head, p.Head.SHA); err != nil {
			return nil, err
		}
		return &model.Event{Name: model.EventMerged, PR: pr, Head: cmp.Or(p.MergeSHA, head)}, nil
	}
	if p.State != "open" {
		return nil, model.NeedsAction("合并时发现 pull request 已被关闭且没有合并；请确认是否被手动关闭，需要的话重开，处理好之后用 foreman resume 继续",
			fmt.Errorf("merge: PR %d is %s and not merged", pr, p.State))
	}
	return merge(ctx, env, call, Request{PR: pr}, head)
}

func merge(ctx context.Context, env Env, call ops.Call, r Request, head string) (*model.Event, error) {
	pr := r.PR
	msg, err := ops.Check(wsintegrate.GateField(env.Check, r.ReqID, "merge message"), squashMessage(env, r.ReqID))
	if err != nil {
		err = fmt.Errorf("merge: squash message not sent: %w", err)
		var refused *privguard.Refusal
		if errors.As(err, &refused) { // a finding needs a person; a scanner that fails is retried
			err = model.NeedsAction("合并提交信息"+wsintegrate.GateWhere(refused)+"没有通过隐私检查（owner 词表或隐私规则），未合并；"+
				"这条信息只由需求号和 session_git 的姓名、邮箱组成，请检查它们与检查器配置", err)
		}
		return nil, err
	}
	if err := headGate(ctx, env, r.ReqID, head); err != nil {
		return nil, err
	}
	if r.Claim != nil {
		if ok, err := r.Claim(ctx); err != nil || !ok {
			return nil, err
		}
	}
	res, err := env.Ops.PRMerge(ctx, call, env.Repo, pr, head, Method, msg)
	if err != nil {
		var c client.Conflict
		if errors.As(err, &c) {
			return conflictEvent(ctx, env, pr, head, c.Message), nil
		}
		var nm client.NotMergeable
		if errors.As(err, &nm) && !needsHuman(nm.Message) {
			// 405 does not say why: a real content conflict with the default
			// branch is merge_conflict, anything else is a pending wait.
			if ev := conflictEvent(ctx, env, pr, head, nm.Message); len(ev.FailingTests) > 0 {
				return ev, nil
			}
		}
		return waitOrError(err, r)
	}
	if !res.Merged {
		return nil, fmt.Errorf("merge: PR %d not merged: %s", pr, res.Message)
	}
	return &model.Event{Name: model.EventMerged, PR: pr, Head: res.SHA}, nil
}

// headGate checks the head that is about to be merged, whoever pushed it
// (D-740): a finding needs a person, a check that cannot run is retried. The
// merge request names this head, so one that moves is checked again.
func headGate(ctx context.Context, env Env, reqID, head string) error {
	if env.Gate == nil {
		return errors.New("merge: no privacy gate set, nothing is merged")
	}
	err := env.Gate(ctx, reqID, head)
	if err == nil {
		return nil
	}
	err = fmt.Errorf("merge: head %s not merged: %w", short(head), err)
	var refused *privguard.Refusal
	if errors.As(err, &refused) {
		err = model.NeedsAction(model.PublishedRefusalPrefix+"。位置（文件@提交号:行号 类别）：\n"+wsintegrate.GateReport(refused)+
			"\nforeman 不派 coder：它改不了已推送的提交，foreman 也不强制推送。请推提交的人改写分支 foreman/"+reqID+
			"，把这些内容从提交历史里去掉（另提交删掉不算），之后继续（foreman continue "+reqID+"）；或取消需求（foreman cancel "+reqID+"）", err)
	}
	return err
}

// conflictEvent is merge_conflict (S58) for GitHub's answer that the PR does
// not merge. GitHub names no files and the session repo is not at hand here,
// so the files are computed locally (merge-tree in the integration directory)
// and the text tells the coder what to do; the session's DefaultRef is
// refreshed when its coder starts. When the local merge is clean or fails,
// only GitHub's sentence is reported.
func conflictEvent(ctx context.Context, env Env, pr int, head, msg string) *model.Event {
	ev := &model.Event{Name: model.EventMergeConflict, PR: pr, Head: head, Detail: msg}
	if env.Integ == nil {
		return ev
	}
	_, err := env.Integ.MergeBaseInto(ctx, head, "pull request")
	var ce *wsintegrate.ConflictError
	if errors.As(err, &ce) {
		ev.FailingTests, ev.Conflict = []string{"base-merge conflict"}, true
		ev.Detail = msg + "; real content conflict with the default branch in: " + strings.Join(ce.Files, ", ")
		ev.LogTail = wsintegrate.DefaultConflictTail(ce.Files)
	}
	return ev
}

// waitOrError maps a gate wait or a GitHub rate limit to "try again" (a nil
// event), or lease_wait once the deadline has passed (S45); other errors are
// returned.
//
// The other answers GitHub can give on the merge path (D-196): a moved head or
// base (client.HeadModified, client.BaseModified) is looked at again next Tick
// and counts as a pending wait at the deadline (bounded by merge_waits); a 405
// that names a review or rule only a human can satisfy, a missing PR (404) and
// a refused credential (401/403 that is no rate limit) go to the owner.
func waitOrError(err error, r Request) (*model.Event, error) {
	var w ops.Waiting
	var rl client.RateLimited
	var sl client.SecondaryLimited
	var hm client.HeadModified
	var bm client.BaseModified
	var nm client.NotMergeable
	var nf client.NotFound
	var ua client.Unauthorized
	switch {
	case errors.As(err, &w) || errors.As(err, &rl) || errors.As(err, &sl):
		if r.DeadlinePassed {
			return &model.Event{Name: model.EventLeaseWait, PR: r.PR}, nil
		}
		return nil, nil
	case errors.As(err, &hm) || errors.As(err, &bm):
		return pendingAtDeadline(r), nil
	case errors.As(err, &nm):
		if needsHuman(nm.Message) {
			return nil, model.NeedsAction("GitHub 拒绝合并：分支保护或仓库规则要求人工处理（例如需要审批或合并队列）；请在 GitHub 上满足后用 foreman resume 继续",
				fmt.Errorf("merge: refused by protection: %w", err))
		}
		return pendingAtDeadline(r), nil
	case errors.As(err, &nf):
		return nil, model.NeedsAction("GitHub 找不到这个 pull request 或仓库（404）；请确认 PR 没被删除、token 有权访问，处理好之后用 foreman resume 继续",
			fmt.Errorf("merge: %w", err))
	case errors.As(err, &ua):
		return nil, model.NeedsAction("GitHub 拒绝了 foreman 的凭据（401/403，不是限流）；请检查 token 是否过期或缺少权限，处理好之后用 foreman resume 继续",
			fmt.Errorf("merge: %w", err))
	}
	return nil, err
}

// needsHuman reports a 405 text that waiting cannot clear.
func needsHuman(msg string) bool {
	m := strings.ToLower(msg)
	for _, k := range []string{"approving review", "changes requested", "repository rule", "merge queue", "not allowed"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}
