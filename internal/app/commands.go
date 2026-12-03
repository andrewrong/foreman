package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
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

// heldAsk is the oldest open ask of a requirement.
type heldAsk struct {
	id      string
	options []ask.Option
}

func (a *App) openAskOf(ctx context.Context, req string) (*heldAsk, error) {
	var o heldAsk
	var opts string
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT id, options FROM asks WHERE req_id = ? AND status = 'open'
			ORDER BY sent_at, id LIMIT 1`, req).Scan(&o.id, &opts)
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var raw []model.AskOption
	if err := json.Unmarshal([]byte(opts), &raw); err != nil {
		return nil, err
	}
	for _, r := range raw {
		o.options = append(o.options, ask.Option(r))
	}
	return &o, nil
}

// answerer is the code the owner's Telegram taps use (ask.Answerer over
// ownerAnswer), independent of whether Telegram is on.
func (a *App) answerer() ask.Answerer {
	return ask.Answerer{Store: ask.Store{DB: a.Stores.Work}, Deliver: a.ownerAnswer}
}

// Resume answers the open hold ask of req with resume (state machine H14).
func (a *App) Resume(ctx context.Context, req string) (string, error) {
	o, err := a.openAskOf(ctx, req)
	if err != nil {
		return "", err
	}
	// A handed-off blueprint requirement continues (its notice carries a retry ask, D-243); any other retries its backoff.
	if o == nil || slices.ContainsFunc(o.options, func(x ask.Option) bool { return x.ID == "retry" }) {
		return a.Sched.Drafts().Blueprint().ContinueOr(ctx, req, a.resumeBackoff)
	}
	if !slices.ContainsFunc(o.options, func(x ask.Option) bool { return x.ID == "resume" }) {
		return "", fmt.Errorf("%s 的询问 %s 没有 resume 选项，需由 owner 回答", req, o.id)
	}
	if _, err := a.answerer().Answer(ctx, o.id, "resume"); err != nil {
		return "", err
	}
	return fmt.Sprintf("已继续 %s（回答 %s: resume）", req, o.id), nil
}

// resumeBackoff is Resume of a requirement with no open ask: its steps that wait on the infra
// backoff are retried now (S99, D-151), so that a cause the owner just fixed does not wait out
// the ladder.
func (a *App) resumeBackoff(ctx context.Context, req string) (string, error) {
	var ids []string
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM steps WHERE req_id = ? AND state = 'waiting' AND reason = 'infra' ORDER BY seq`, req)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		return "", err
	}
	if len(ids) == 0 {
		return "", fmt.Errorf("%s 没有等待回答的暂停询问，也没有在退避等待的步骤", req)
	}
	for _, id := range ids {
		if _, err := a.Engine.Transition(ctx, a.Stores.Work, id, state.Event{Name: model.EventStepResume}); err != nil {
			return "", err
		}
	}
	a.traceOwner(ctx, req, runrecord.ActionResume, "backoff")
	return fmt.Sprintf("已让 %s 在退避等待的步骤立即重试：%s", req, strings.Join(ids, "、")), nil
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
	case !errors.Is(err, lifecycle.ErrLegacyFlow):
		return "", err
	}
	var live int
	if err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM steps WHERE req_id = ? AND state NOT IN ('done', 'dropped')`, req).Scan(&live)
	}); err != nil {
		return "", err
	}
	if live == 0 {
		return "", fmt.Errorf("%s 不存在或已结束", req)
	}
	o, err := a.openAskOf(ctx, req)
	if err != nil {
		return "", err
	}
	how := "owner_drop"
	if o != nil && slices.ContainsFunc(o.options, func(x ask.Option) bool { return x.ID == "drop" }) {
		how = "回答 " + o.id + ": drop"
		_, err = a.answerer().Answer(ctx, o.id, "drop")
	} else {
		var out state.ReqOutcome
		out, err = a.Engine.TransitionReq(ctx, a.Stores.Work, req, state.Event{Name: "owner_drop", DropReason: "cancelled by the development session"})
		if err == nil && out.Ignored {
			err = fmt.Errorf("%s 已结束或不接受取消", req)
		}
		if err == nil {
			a.traceOwner(ctx, req, runrecord.ActionCancel, "owner_drop")
		}
	}
	if err != nil {
		return "", err
	}
	// The PR, the remote branch and the session repo are the scheduler's to
	// clean up (the reconciler row for dropped requirements), on its next pass.
	return fmt.Sprintf("已取消 %s（%s）", req, how), nil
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
