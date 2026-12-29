package context

import (
	"context"
	"time"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// D-684: GitHub does not start a hosted job when a private repository's Actions
// minutes are used up. Such a failure says nothing about the code.

// quotaMark keys the rerun time of the quota wait in MarkRerun and RerunAt,
// apart from the one transient rerun a head has.
const quotaMark = "#quota"

// QuotaRerunKey is the RerunAt key of head's last quota rerun.
func QuotaRerunKey(head string) string { return head + quotaMark }

// The failed jobs are asked to run again on a later look: every quotaLook for
// the first attempts of a run, then every quotaSpacing, because GitHub allows
// 50 reruns of a run and the quota may stay empty until the monthly reset.
const (
	quotaLook    = 15 * time.Minute // the wait of the state machine (B119)
	quotaQuick   = 4
	quotaSpacing = 16 * time.Hour
)

// quotaBlocked: there are failed jobs on sha and GitHub refused them for billing.
func quotaBlocked(ctx context.Context, env L1Env, call ops.Call, sha string, failed []ops.CheckRun) (bool, error) {
	if len(failed) == 0 {
		return false, nil
	}
	ids := make([]int64, len(failed))
	for i, c := range failed {
		ids[i] = c.ID
	}
	return env.Ops.QuotaBlocked(ctx, call, env.Repo, sha, ids)
}

// readQuota is a failure that is only the empty quota: the rerun of a later
// look, or the l1_fail that makes the requirement wait.
func readQuota(ctx context.Context, env L1Env, r L1Request) (L1Result, error) {
	at := r.QuotaRerunAt
	forced := !at.IsZero() && at.Unix() == 0 // the owner's continue: rerun now
	if !at.IsZero() && r.Now.Sub(at) < rerunShowsWithin && endedBefore(r.Runs, at) {
		return L1Result{State: L1Pending, Event: pendingEvent(r)}, nil // the old attempt is still listed
	}
	every := quotaLook
	for _, run := range r.Runs {
		if run.RunAttempt > quotaQuick {
			every = quotaSpacing
		}
	}
	due := r.Now.Sub(at) >= every && endedBefore(r.Runs, r.Now.Add(-quotaLook+time.Minute))
	if !r.Now.IsZero() && (forced || due) {
		if r.MarkRerun != nil {
			if err := r.MarkRerun(ctx, QuotaRerunKey(r.Head)); err != nil {
				return L1Result{}, err
			}
		}
		refusal, err := rerunFailed(ctx, env, r, r.Runs)
		if err != nil {
			return L1Result{}, err
		}
		if refusal == nil {
			return L1Result{State: L1Rerun}, nil
		}
	}
	return L1Result{State: L1Fail, Event: &model.Event{Name: model.EventL1Fail, Head: r.Head, PR: r.PR, CIQuota: true,
		LogTail: "GitHub did not start the jobs: the Actions quota or spending limit is used up"}}, nil
}
