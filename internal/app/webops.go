package app

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/clock"
)

// WebOpHook is the daemon's web write operations (D-507): answer, cancel and
// resume run the very App methods the CLI commands run, so no business rule is
// written twice. Every call, allowed or refused, is a web_audit row. Cancel is
// destructive, so the body must say confirm.
func (a *App) WebOpHook(clk clock.Clock) server.WebOpHook {
	return func(ctx context.Context, op string, c server.WebOpCommand) server.WebOpReply {
		msg, err := a.runWebOp(ctx, op, c)
		result, reason := "allowed", ""
		if err != nil {
			result, reason = "refused", err.Error()
		}
		aerr := a.auditWebOp(ctx, clk.Now().UTC(), op, c, result, reason)
		switch {
		case err != nil:
			return server.WebOpReply{Reason: reason}
		case aerr != nil:
			// The operation ran; the owner must not retry a cancel that happened.
			return server.WebOpReply{OK: true, Message: msg + "（审计记录写入失败：" + aerr.Error() + "）"}
		}
		return server.WebOpReply{OK: true, Message: msg}
	}
}

func (a *App) runWebOp(ctx context.Context, op string, c server.WebOpCommand) (string, error) {
	switch op {
	case "answer":
		if c.Ask == "" {
			return "", errors.New("缺少询问编号")
		}
		if c.Option == "" {
			return "", errors.New("请选择一个选项")
		}
		return a.Answer(context.WithValue(ctx, ownerKey{}, true), c.Ask, c.Option, "", c.Reason)
	case "cancel":
		if c.Req == "" {
			return "", errors.New("缺少需求编号")
		}
		if !c.Confirm {
			return "", errors.New("取消需要确认（confirm）")
		}
		return a.Cancel(ctx, c.Req)
	case "resume":
		if c.Req == "" {
			return "", errors.New("缺少需求编号")
		}
		return a.Resume(ctx, c.Req, c.Reason)
	}
	return "", errors.New("未知操作 " + op)
}

func (a *App) auditWebOp(ctx context.Context, now time.Time, op string, c server.WebOpCommand, result, reason string) error {
	target := c.Req
	if op == "answer" {
		target = c.Ask
	}
	return a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO web_audit (ts, op, source, result, reason, target, option, note) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			now.Format(time.RFC3339Nano), op, "web", result, reason, target, c.Option, c.Reason)
		return err
	})
}
