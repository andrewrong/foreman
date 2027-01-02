package bpapply

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// TimeLayout is the fixed-width format internal/pipeline/state writes.
const TimeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// The notify_queue kinds of the owner's outcome lines (D-360): one short Chinese
// line when a requirement is handed off, dropped or its draft rejected. They sit
// beside the long recorded notices (handoff, cancelled, intake_rejected), which
// stay unsent (D-290); the ask pump pushes these as written.
const (
	kindOutcomeHandoff = "outcome_handoff"
	kindOutcomeDropped = "outcome_dropped"
	KindOutcomeRejects = "outcome_rejected"
	outcomeReasonRunes = 80
	// handoffReasonRunes bounds the cause in a hand-off line: long enough to show
	// what failed (D-414), short enough for one Telegram line.
	handoffReasonRunes = 240
	// kindWindowNote is a note for the requirement window of a project (D-414);
	// the app drains it into the window's mailbox. It is not an owner kind, so the
	// ask pump never pushes it.
	kindWindowNote = "window_note"
)

// OutcomeReason is the first line of a failure text, cut to outcomeReasonRunes.
func OutcomeReason(s string) string { return state.ReasonLine(s, outcomeReasonRunes) }

// QueueOutcome writes one outcome line once per (kind, subject).
func QueueOutcome(ctx context.Context, tx *sql.Tx, kind, reqID, subject, msg, now string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		SELECT ?, NULLIF(?, ''), ?, ?, ? WHERE NOT EXISTS (SELECT 1 FROM notify_queue WHERE kind = ? AND subject = ?)`,
		kind, reqID, subject, msg, now, kind, subject)
	return err
}

// queueHandoffOutcome records the hand-off in the ledger and routes it by class
// (D-454, D-456): only what is the owner's gets an owner line at once. A foreman
// fault goes to main_notes (leaveFaultNote), a requirement-level problem to its
// requirement window; the owner hears of those only on escalation
// (state.EscalateHandoffs). Each hand-off is its own outcome (the subject
// carries the time).
func queueHandoffOutcome(ctx context.Context, tx *sql.Tx, reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event, now string) error {
	body := failureOf(ev, out.Machine)
	if why := state.ReasonLine(reasonText(ev), handoffReasonRunes); why != "" {
		body += "（" + why + "）"
	}
	class := firstNonEmpty(out.Machine.HandoffClass, blueprint.ClassOwner)
	if out.To == blueprint.HandedOff {
		if err := state.RecordHandoff(ctx, tx, reqID, class, before.State, body, now); err != nil {
			return err
		}
	}
	if class == blueprint.ClassForeman || out.Machine.Fault != "" { // D-456: main_notes only
		return nil
	}
	if err := QueueOutcome(ctx, tx, kindWindowNote, reqID, reqID+"@"+now, windowNote(reqID, before, out, ev), now); err != nil {
		return err
	}
	if class != blueprint.ClassOwner { // a window has it; the owner hears of it on escalation
		return nil
	}
	// D-414: H5 is a requirement-level problem for the requirement window; no ask is sent (D-110 2).
	project := projectOf(reqID)
	msg := " " + before.State + " 已转人工：" + body
	if out.To == blueprint.HandedOff {
		msg += "；需求本身的问题"
	}
	next := "重试"
	if out.Machine.HandoffPublished {
		next = "改写分支后继续"
	}
	action := "\n你要做的：去 " + project + " 窗口看 " + reqID + "（需求窗口已收到留言，" + next + "或放弃在那边定；这里没有按钮）"
	return QueueOutcome(ctx, tx, kindOutcomeHandoff, reqID, reqID+"@"+now, model.ReqLineTx(ctx, tx, reqID, msg)+action, now)
}

// windowNote is the full text left in the project's requirement window when a
// requirement is handed off for a requirement-level reason (D-414): where it
// stopped, why, and the commands that settle it.
func windowNote(reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event) string {
	var b strings.Builder
	b.WriteString(reqID + " 在 " + before.State + " 阶段已转人工：" + failureOf(ev, out.Machine))
	if n := before.RepairRounds; n > 0 {
		b.WriteString(fmt.Sprintf("（已修复 %d/%d 轮）", n, blueprint.RepairCap))
	}
	if why := reasonText(ev); why != "" {
		b.WriteString("\n原因：" + why)
	}
	if !out.Machine.HandoffPublished { // D-741: the reason says what to do
		b.WriteString("\n如果是 spec 或需求本身冲突：先改需求或 spec，再重试。")
		b.WriteString("\n重试（分支没动也可以，修复轮重新计数）：foreman continue " + reqID)
		b.WriteString("\n放弃：foreman cancel " + reqID)
	}
	return b.String()
}

func queueDroppedOutcome(ctx context.Context, tx *sql.Tx, reqID, step, reason, now string) error {
	line := model.ReqLineTx(ctx, tx, reqID, " "+step+" 已放弃："+OutcomeReason(reason))
	// D-706: whoever in the window waits for it. A cancel does not say who asked, so a window also hears of its own.
	if err := QueueOutcome(ctx, tx, model.KindWindowNews, reqID, reqID, line, now); err != nil {
		return err
	}
	return QueueOutcome(ctx, tx, kindOutcomeDropped, reqID, reqID, line+"\n你要做的：无需操作（需求已放弃，PR 与分支由 foreman 清理）", now)
}
