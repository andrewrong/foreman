package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The notify_queue kinds of the owner's outcome lines (D-360): one short Chinese
// line when a requirement is handed off, dropped or its draft rejected. They sit
// beside the long recorded notices (handoff, cancelled, intake_rejected), which
// stay unsent (D-290); the ask pump pushes these as written.
const (
	kindOutcomeHandoff = "outcome_handoff"
	kindOutcomeDropped = "outcome_dropped"
	kindOutcomeRejects = "outcome_rejected"
	outcomeReasonRunes = 80
)

// outcomeReason is the first line of a failure text, cut to outcomeReasonRunes.
func outcomeReason(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return decide.TruncRunes(l, outcomeReasonRunes)
		}
	}
	return ""
}

// queueOutcome writes one outcome line once per (kind, subject).
func queueOutcome(ctx context.Context, tx *sql.Tx, kind, reqID, subject, msg, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, NULLIF(?, ''), ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)`,
		kind, reqID, subject, msg, now, kind, subject)
	return err
}

// queueHandoffOutcome tells the owner a requirement stopped: the step it was in,
// what failed, and, when it waits for a choice, that retry or drop is his.
// Each hand-off is its own outcome (the subject carries the time), so a
// requirement that is continued and stops again is told again.
func queueHandoffOutcome(ctx context.Context, tx *sql.Tx, reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event, now string) error {
	msg := " " + before.State + " 已转人工：" + failureOf(ev, out.Machine)
	if why := outcomeReason(reasonText(ev)); why != "" {
		msg += "（" + why + "）"
	}
	action := "\n你要做的：在 Telegram 的询问里点“重试”（分支没动也可以）或“放弃”；也可以在终端执行 foreman continue " + reqID + "（重试）或 foreman cancel " + reqID + "（放弃）"
	body := strings.TrimPrefix(msg, " "+before.State+" 已转人工：")
	switch {
	case out.Machine.Fault != "" && out.Machine.Fault == before.ResumedFault: // D-368: this release did not cure it
		msg = " " + before.State + " 阶段：新版本上仍是同一个 foreman 故障：" + body + "；继续停在开发会话处理"
		action = "\n你要做的：无需操作（开发会话继续修，修好的新版本上线后会再自动重试）"
	case ev.SharedWith != "": // D-381: the same failure sits on an unrelated requirement
		msg = " " + before.State + " 阶段：这是 foreman 自己的问题，需要主窗口修复（同样的失败也卡住了 " + ev.SharedWith + "，不是需求本身的错）：" + body
		action = "\n你要做的：无需操作（主窗口修复 foreman 后，新版本上线会自动重试一次，不需要你点重试或放弃）"
	case out.Machine.Fault != "":
		msg = " " + before.State + " 阶段 foreman 自身故障：" + body + "；开发会话处理中"
		action = "\n你要做的：无需操作（开发会话修复后，新版本上线会自动重试一次）"
	case out.To == blueprint.HandedOff:
		msg += "；需要你选择：重试或放弃"
	}
	return queueOutcome(ctx, tx, kindOutcomeHandoff, reqID, reqID+"@"+now, model.ReqLineTx(ctx, tx, reqID, msg)+action, now)
}

func queueDroppedOutcome(ctx context.Context, tx *sql.Tx, reqID, step, reason, now string) error {
	return queueOutcome(ctx, tx, kindOutcomeDropped, reqID, reqID, model.ReqLineTx(ctx, tx, reqID, " "+step+" 已放弃："+outcomeReason(reason))+"\n你要做的：无需操作（需求已放弃，PR 与分支由 foreman 清理）", now)
}

// queueRejectOutcome tells the owner a draft was rejected, under the requirement
// id the draft or its file name gives (else the file name), once per file.
func (dr *Drafts) queueRejectOutcome(ctx context.Context, name string, raw []byte, reasons string) error {
	who := draftReqID(name, raw)
	if who == "" {
		who = name
	}
	var d struct{ Spec struct{ Title, Goal string } }
	_ = json.Unmarshal(raw, &d)
	msg := model.ReqLine(who, d.Spec.Title, d.Spec.Goal, 0, " intake 已拒绝："+outcomeReason(reasons)) + "\n你要做的：无需操作（写草稿的开发会话看 .err.txt 改好后重投）"
	return dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
		return queueOutcome(ctx, tx, kindOutcomeRejects, "", name, msg, dr.d.Clock.Now().UTC().Format(timeLayout))
	})
}
