package lifecycle

import (
	"context"
	"database/sql"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/pipeline/state/blueprint"
)

// noteMaxBytes keeps a fault note inside what the main_notes store takes
// (note.MaxText, D-378); lifecycle may not import notify, so the bound is kept here.
const noteMaxBytes = 2000

// faultNoteFrom is the from_window of notes foreman leaves for itself.
const faultNoteFrom = "foreman"

// leaveFaultNote tells the development window about a hand-off caused by
// foreman itself (D-384): a row in main_notes in the same transaction as the
// hand-off, with the requirement ids, the failure signature, the log tail and
// the run. It does not message the owner: he hears only through the escalation
// (D-456). When
// the failure is shared with another requirement, that one becomes a fault too,
// so the next release resumes it as well.
func leaveFaultNote(ctx context.Context, tx *sql.Tx, reqID string, before blueprint.Machine, out blueprint.Outcome, ev blueprint.Event, now string) error {
	fault := out.Machine.Fault != ""
	if !fault && out.Machine.HandoffClass != blueprint.ClassForeman { // D-454: a foreman-class hand-off with no fault key still goes to main
		return nil
	}
	ids := reqID
	if fault && ev.SharedWith != "" {
		ids += "、" + ev.SharedWith
		if err := state.MarkSharedFault(ctx, tx, ev.SharedWith, out.Machine.Fault, ev.Release); err != nil {
			return err
		}
	}
	run, err := state.LastRunID(ctx, tx, reqID)
	if err != nil {
		return err
	}
	title, how := "foreman 自身故障交接，需要主窗口修复（owner 没有被通知，超过升级时间无人处理才会转给他）", "修好并发布新版本后，已交接的需求会自动重试一次（D-368）；"
	if fault && out.Machine.Fault == before.ResumedFault { // D-368 4: the release that resumed it did not cure it
		title = "新版本上仍是同一个 foreman 故障，继续停在主窗口（owner 没有被通知，超过升级时间无人处理才会转给他）"
	}
	if !fault { // D-454: no automatic retry; main settles it with foreman answer or continue, else it reaches the owner after the escalation time
		title, how = "需求交接，原因在 foreman 一侧（工具、环境、默认分支或验收命令与代码不符），请主窗口处理",
			"处理后用 foreman continue "+reqID+" --reason \"...\" 重试（或 foreman answer，说明原因）；超过升级时间无人处理会转给 owner；"
	}
	head := title + "\n需求：" + ids + "\n失败：" + failureOf(ev, out.Machine) + "\n运行：" + firstNonEmpty(run, "（无）") +
		"\n" + how + "处理完请 foreman note done 本条。\n日志末尾：\n"
	return state.AddMainNote(ctx, tx, faultNoteFrom, head, ev.LogTail, outcomeReason(state.Redact(ev.Detail)), noteMaxBytes, now)
}
