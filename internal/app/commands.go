package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/report/runrecord"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The commands of the development session (D-110 3), served on the socket:
// `foreman resume <req>`, `foreman cancel <req>` and `foreman resume-all`.

// Resume is `foreman continue` of a handed-off blueprint requirement (D-243).
// A requirement of the removed legacy flow is refused (D-262).
// A non-empty reason is guidance for the requirement's next coder Run (D-441).
func (a *App) Resume(ctx context.Context, req, reason string) (string, error) {
	msg, err := a.Sched.Drafts().Blueprint().Continue(lifecycle.WithGuidance(ctx, reason), req)
	return msg, flowError(req, err)
}

// flowError words the two ways a requirement id cannot be driven.
func flowError(req string, err error) error {
	switch {
	case errors.Is(err, lifecycle.ErrLegacyFlow):
		return fmt.Errorf("%s 是已归档的 legacy 流程需求，legacy 流程已移除，不再有任何操作；请用蓝图流程重新提交", req)
	case errors.Is(err, lifecycle.ErrNoRequirement):
		return fmt.Errorf("%s 不存在", req)
	}
	return err
}

// Cancel drops req. With an open hold ask that offers drop it answers drop
// (H16); otherwise it uses the owner's terminate path (H24, owner_drop),
// which the state machine allows from every hold. Then it closes the PR and
// deletes the remote branch.
func (a *App) Cancel(ctx context.Context, req string) (string, error) {
	// A blueprint requirement has no steps: the machine's owner_drop ends it and
	// its runs (D-240).
	switch err := a.Sched.Drafts().Blueprint().Cancel(ctx, req); {
	case err == nil:
		// The coder slot of the pseudo step is the host's to give back.
		if err := a.Sched.BlueprintHost().Release(ctx, req); err != nil {
			return "", err
		}
		a.traceOwner(ctx, req, runrecord.ActionCancel, "owner_drop")
		return fmt.Sprintf("已取消 %s（owner_drop）", req), nil
	case errors.Is(err, blueprint.ErrNotApplicable):
		// Idempotent (D-261): a second cancel, or one of a requirement that is
		// over, changes nothing and says so.
		return fmt.Sprintf("%s 已结束，无需取消（未做任何改动）", req), nil
	default:
		return "", flowError(req, err)
	}
}

// Answer is `foreman answer <Q-id> <option-id>`: the same answer function a
// Telegram tap reaches (D-281), so option validation, the state transition and
// closing the ask are not repeated here.
func (a *App) Answer(ctx context.Context, askID, option, by, reason string) (string, error) {
	an := ask.Answerer{Store: ask.Store{DB: a.Stores.Work}, Deliver: a.ownerAnswer}
	// D-439: the reason is also guidance for the requirement's next coder Run.
	res, err := an.Answer(state.WithAnswerer(lifecycle.WithGuidance(ctx, reason), by), askID, option) // D-454: the ledger records who answered
	switch {
	case errors.Is(err, ask.ErrUnknownAsk):
		return "", fmt.Errorf("询问 %s 不存在（用 foreman asks 查看未回答的询问）", askID)
	case err != nil:
		return "", err
	case res.Stale:
		return "", errors.New(res.Summary())
	}
	if by != "" { // D-387: a window answered in the owner's name; say who and why
		a.traceOwner(ctx, res.Ask.ReqID, runrecord.ActionFor(option),
			fmt.Sprintf("%s answered %s with %s on the owner's behalf: %s", by, askID, option, reason))
	}
	return fmt.Sprintf("%s（%s，%s）", res.Summary(), askID, res.Ask.ReqID), nil
}

// Asks is `foreman asks`: one line per open ask with its Q-id, requirement,
// H-code, the first line of the question and its option ids (D-281).
func (a *App) Asks(ctx context.Context) (string, error) {
	rows, err := ask.Store{DB: a.Stores.Work}.Open(ctx)
	if err != nil {
		return "", err
	}
	if len(rows) == 0 {
		return "没有未回答的询问", nil
	}
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		ids := make([]string, 0, len(r.Options))
		for _, o := range r.Options {
			ids = append(ids, o.ID)
		}
		q := r.What
		if r.Title != "" {
			q = r.Title
		}
		q, _, _ = strings.Cut(q, "\n")
		lines = append(lines, fmt.Sprintf("%s  %s  %s  %s  选项：%s", r.ID, r.ReqID, r.HItem, q, strings.Join(ids, " / ")))
	}
	return strings.Join(lines, "\n"), nil
}

// ResumeAll closes the global circuit breaker (D-110 1).
func (a *App) ResumeAll(ctx context.Context) (string, error) {
	if a.breaker == nil {
		return "", errors.New("熔断器未启用")
	}
	was, err := a.breaker.Reset(ctx)
	if err != nil {
		return "", err
	}
	if !was {
		return "全局熔断未触发，无需解除", nil
	}
	return "已解除全局熔断，恢复派发", nil
}

// recordDevHolds appends one issue-log entry per open technical-hold ask
// (H5, H7) not yet logged (D-110 2). Their asks are not sent to the owner.
func (a *App) recordDevHolds(ctx context.Context) {
	if a.issues == nil || a.Stores == nil {
		return
	}
	failure.RecordForemanHolds(ctx, a.Stores.Work, a.issues)
	type hold struct{ id, req, h, what string }
	var holds []hold
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, req_id, h_item, what FROM asks
			WHERE status = 'open' AND h_item IN `+model.DevHoldsSQL()+` ORDER BY sent_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var h hold
			if err := rows.Scan(&h.id, &h.req, &h.h, &h.what); err != nil {
				return err
			}
			holds = append(holds, h)
		}
		return rows.Err()
	})
	if err != nil {
		return
	}
	for _, h := range holds {
		_ = a.issues.AddOnce(failure.IssueEntry{Project: model.ProjectOf(h.req), Where: h.req, Class: failure.ClassHold, Command: h.id,
			Reason: h.h, Log: failure.LogLines(h.what)})
	}
}

// IssueLines are the open foreman issues, for `foreman status`.
func (a *App) IssueLines() []string {
	if a.issues == nil {
		return nil
	}
	held := failure.HeldLines(context.Background(), a.Stores.Work) // requirements waiting for a foreman fix (D-138 2)
	return append(held, a.issues.Lines(func(project string) bool {
		for _, p := range a.Projects {
			if p.ProjectID == project && p.health != nil {
				return !p.health.Open()
			}
		}
		return false
	})...)
}

// ReqAfter is server.Source.ReqAfter: `foreman req after add|rm <req> <prereq>...` (D-188).
func (a *App) ReqAfter(ctx context.Context, op, req string, after []string) (string, error) {
	switch op {
	case "add":
		return a.Sched.Drafts().AddAfter(ctx, req, after)
	case "rm":
		return a.Sched.Drafts().RemoveAfter(ctx, req, after)
	}
	return "", fmt.Errorf("req after: unknown operation %q (add or rm)", op)
}

// ReqPriority is server.Source.ReqPriority: `foreman req priority <req> <P0..P3>` (D-187).
// It is the state engine's write and takes effect from the next Tick; a running
// session is not interrupted.
func (a *App) ReqPriority(ctx context.Context, req, priority string) (string, error) {
	prev, err := a.Engine.SetPriority(ctx, a.Stores.Work, req, priority)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s 优先级 %s -> %s（从下一轮调度起生效，已在跑的会话不打断）", req, prev, priority), nil
}
