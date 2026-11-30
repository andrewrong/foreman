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
	"strings"

	"github.com/andrewrong/foreman/internal/forge/client"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
	"github.com/andrewrong/foreman/internal/workspace/git"
	wsintegrate "github.com/andrewrong/foreman/internal/workspace/integrate"
)

// Env is what the stage needs.
type Env struct {
	Integ *wsintegrate.Dir
	Ops   *ops.Ops
	Repo  ops.Repo
	// Check turns the PR title and body into privguard.Checked (P2 plus the
	// owner's terms list, D-126 2). Nil, or an error from it, sends no PR text.
	Check privguard.Checker
}

// Request is one reconcile of a waiting(ci) integrate step.
type Request struct {
	ReqID, Title, Body string
	// BodyMustMatch is pr.body_must_match: Body is checked against it before a
	// PR is created (D-101); a miss opens no PR and ends in l1_fail.
	BodyMustMatch []string
	PR            int // known PR number from the pull_requests row, 0 if none yet
	Priority      gate.Priority
	Caller        gate.Caller
	// DeadlinePassed is set when the step's 35m ci deadline has passed: only
	// then do "still running" and "quota wait" become ci_progress / lease_wait
	// events (state-machine dims.counters.ci_extensions).
	DeadlinePassed bool
	// Reruns is E-PR.l1_reruns (head sha -> count); MarkRerun records one
	// before it is issued (see ctxmd.L1Request).
	Reruns    map[string]int
	MarkRerun func(ctx context.Context, head string) error
	// PushedHead is the head of the last successful push (D-119 2): the
	// branch is pushed only when its head differs. PollDue says GitHub may be
	// polled now (D-119 1); when false the call makes no GitHub request.
	PushedHead string
	PollDue    bool
}

// Result is what the call learned. PR and Head are facts for the
// pull_requests row; Event is nil while L1 is still running.
type Result struct {
	PR     int
	Head   string
	Event  *model.Event
	Pushed bool // the branch was pushed this call
	Polled bool // GitHub was asked about the PR this call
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
		if err := env.Integ.Push(ctx, r.ReqID); err != nil {
			var refused *privguard.Refusal
			if errors.As(err, &refused) {
				// Nothing was pushed. The findings go back as a check failure
				// (S31/S32) so the coder fixes them; they carry no matched text.
				res.Event = pushRefused(head, r.PR, refused)
				return res, nil
			}
			return Result{}, fmt.Errorf("integrate: push: %w", err)
		}
		res.Pushed = true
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
	if pr == nil {
		title, _, err := privguard.CheckText(env.Check, r.Title)
		if err != nil {
			return res, fmt.Errorf("pull request text not sent: %w", err)
		}
		body, _, err := privguard.CheckText(env.Check, r.Body)
		if err != nil {
			return res, fmt.Errorf("pull request text not sent: %w", err)
		}
		// The required lines are matched against the checked body: a line the
		// redaction replaced no longer matches, and that fails the check.
		probs, err := BodyProblems(body.String(), r.BodyMustMatch)
		if err != nil {
			return res, err
		}
		if len(probs) > 0 {
			res.Event = &model.Event{Name: model.EventL1Fail, Head: head, FailingTests: []string{"pr.body_must_match"},
				LogTail: "pull request not opened: " + strings.Join(probs, "; ")}
			return res, nil
		}
		created, err := env.Ops.PRCreate(ctx, call, env.Repo, ops.NewPR{Title: title, Head: branch, Base: env.Integ.Default, Body: body})
		if err != nil {
			return res, quotaOrError(err, r, &res)
		}
		res.PR = created.Number
		return res, nil // L1 starts now; the next poll reads it
	}
	res.PR = pr.Number
	detail, ok := poll.Details[pr.Number]
	if !ok || detail.PR.Head.SHA != head {
		return res, pending(r, &res) // GitHub has not seen our head yet
	}
	l1, err := ctxmd.ReadL1(ctx, ctxmd.L1Env{Ops: env.Ops, Repo: env.Repo}, ctxmd.L1Request{Head: head, PR: pr.Number, Call: call, Checks: detail.Checks, BaseRun: poll.BaseRun,
		Reruns: r.Reruns[head], MarkRerun: r.MarkRerun, DeadlinePassed: r.DeadlinePassed})
	if err != nil {
		return res, quotaOrError(err, r, &res)
	}
	res.Event = l1.Event
	return res, nil
}

// pushRefused is the l1_fail event of a refused push: one line per finding,
// "file:line: kind [rule]" or "commit:<sha> ...", and no matched text.
func pushRefused(head string, pr int, r *privguard.Refusal) *model.Event {
	lines := []string{"push refused by privguard: the diff or commit metadata holds something that must not be published; remove it (the matched text is not shown)"}
	for _, f := range r.Findings {
		lines = append(lines, f.String())
	}
	return &model.Event{Name: model.EventL1Fail, PR: pr, Head: head, FailingTests: []string{"privguard"}, LogTail: strings.Join(lines, "\n")}
}

// pending is "GitHub has not seen the head yet": no check run exists, so at
// the deadline it is the same as "no run found" (ACR-24, S33).
func pending(r Request, res *Result) error {
	if r.DeadlinePassed {
		res.Event = &model.Event{Name: model.EventDeadlinePassed, PR: res.PR, Head: res.Head,
			Detail: "GitHub has not seen the head"}
	}
	return nil
}

// quotaOrError maps a gate wait or a GitHub rate limit to lease_wait (only at
// the deadline, S37); every other error is returned.
func quotaOrError(err error, r Request, res *Result) error {
	var w ops.Waiting
	var rl client.RateLimited
	var sl client.SecondaryLimited
	if errors.As(err, &w) || errors.As(err, &rl) || errors.As(err, &sl) {
		if r.DeadlinePassed {
			res.Event = &model.Event{Name: model.EventLeaseWait, PR: res.PR}
		}
		return nil
	}
	return err
}
