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
	if out.Machine.Fault != "" && out.Machine.Fault == before.ResumedFault { // D-368: this release did not cure it
		msg = " " + before.State + " 阶段：新版本上仍是同一个 foreman 故障：" + strings.TrimPrefix(msg, " "+before.State+" 已转人工：") + "；继续停在开发会话处理，你无需操作"
	} else if out.Machine.Fault != "" {
		msg = " " + before.State + " 阶段 foreman 自身故障：" + strings.TrimPrefix(msg, " "+before.State+" 已转人工：") + "；开发会话处理中，你无需操作"
	} else if out.To == blueprint.HandedOff {
		msg += "；需要你选择：重试或放弃（foreman continue " + reqID + "）"
	}
	return queueOutcome(ctx, tx, kindOutcomeHandoff, reqID, reqID+"@"+now, model.ReqLineTx(ctx, tx, reqID, msg), now)
}

func queueDroppedOutcome(ctx context.Context, tx *sql.Tx, reqID, step, reason, now string) error {
	return queueOutcome(ctx, tx, kindOutcomeDropped, reqID, reqID, model.ReqLineTx(ctx, tx, reqID, " "+step+" 已放弃："+outcomeReason(reason)), now)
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
	msg := model.ReqLine(who, d.Spec.Title, d.Spec.Goal, 0, " intake 已拒绝："+outcomeReason(reasons))
	return dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
		return queueOutcome(ctx, tx, kindOutcomeRejects, "", name, msg, dr.d.Clock.Now().UTC().Format(timeLayout))
	})
}
