package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/notify/ask"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The commands of the development session (D-110 3), served on the socket:
// `foreman resume <req>`, `foreman cancel <req>` and `foreman resume-all`.

// remoteCleaner is what Cancel needs of GitHub: ops.Ops (OP-13, OP-14).
type remoteCleaner interface {
	PRClose(ctx context.Context, call ops.Call, r ops.Repo, n int) error
	RefDelete(ctx context.Context, call ops.Call, r ops.Repo, branch string) error
}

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
	var raw []struct{ ID, Label string }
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
	if o == nil {
		return "", fmt.Errorf("%s 没有等待回答的暂停询问", req)
	}
	if !slices.ContainsFunc(o.options, func(x ask.Option) bool { return x.ID == "resume" }) {
		return "", fmt.Errorf("%s 的询问 %s 没有 resume 选项，需由 owner 回答", req, o.id)
	}
	if _, err := a.answerer().Answer(ctx, o.id, "resume"); err != nil {
		return "", err
	}
	return fmt.Sprintf("已继续 %s（回答 %s: resume）", req, o.id), nil
}

// Cancel drops req. With an open hold ask that offers drop it answers drop
// (H16); otherwise it uses the owner's terminate path (H24, owner_drop),
// which the state machine allows from every hold. Then it closes the PR and
// deletes the remote branch.
func (a *App) Cancel(ctx context.Context, req string) (string, error) {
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
	}
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("已取消 %s（%s）", req, how)
	if warn := a.cleanRemote(ctx, req); len(warn) > 0 {
		msg += "；" + strings.Join(warn, "；")
	}
	return msg, nil
}

// cleanRemote closes the requirement's open PR and deletes its remote branch
// (reconciler: a dropped requirement with a PR or remote branch). A missing PR
// or branch is nothing to do; a failure is returned as a warning, the drop
// itself stands.
func (a *App) cleanRemote(ctx context.Context, req string) (warnings []string) {
	p := a.projectOf(req)
	if p == nil || a.cleaner == nil {
		return nil
	}
	var branch string
	var number sql.NullInt64
	var prState sql.NullString
	err := a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT r.branch, p.number, p.state FROM requirements r
			LEFT JOIN pull_requests p ON p.req_id = r.id WHERE r.id = ?`, req).Scan(&branch, &number, &prState)
	})
	if err != nil {
		return []string{"未能读取 PR 与分支：" + err.Error()}
	}
	call := ops.Call{Priority: gate.P1, Caller: gate.Caller{Project: p.ProjectID, RequirementID: req, Role: "foreman"}}
	if number.Valid && number.Int64 > 0 && prState.String != "merged" && prState.String != "closed" {
		if err := a.cleaner.PRClose(ctx, call, p.Repo, int(number.Int64)); err != nil {
			warnings = append(warnings, fmt.Sprintf("关闭 PR #%d 失败：%v", number.Int64, err))
		}
	}
	if branch != "" && number.Valid {
		if err := a.cleaner.RefDelete(ctx, call, p.Repo, branch); err != nil {
			warnings = append(warnings, fmt.Sprintf("删除远端分支 %s 失败：%v", branch, err))
		}
	}
	return warnings
}

func (a *App) projectOf(req string) *Project {
	for _, p := range a.Projects {
		if p.ProjectID == model.ProjectOf(req) {
			return p
		}
	}
	return nil
}

// ResumeAll closes the global circuit breaker (D-110 1).
func (a *App) ResumeAll(ctx context.Context) (string, error) {
	if a.breaker == nil {
		return "", errors.New("熔断器未启用")
	}
	was, err := a.breaker.reset(ctx)
	if err != nil {
		return "", err
	}
	if !was {
		return "全局熔断未触发，无需解除", nil
	}
	return "已解除全局熔断，恢复派发", nil
}

// BreakerReason is the Chinese cause of an open breaker, "" when closed.
func (a *App) BreakerReason() string {
	if a.breaker == nil {
		return ""
	}
	return a.breaker.reason()
}

// recordDevHolds appends one issue-log entry per open technical-hold ask
// (H5, H7) not yet logged (D-110 2). Their asks are not sent to the owner.
func (a *App) recordDevHolds(ctx context.Context) {
	if a.issues == nil || a.Stores == nil {
		return
	}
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
		_ = a.issues.addOnce(issueEntry{Project: model.ProjectOf(h.req), Where: h.req, Class: issueClassHold, Command: h.id,
			Reason: h.h, Log: logLines(h.what)})
	}
}
