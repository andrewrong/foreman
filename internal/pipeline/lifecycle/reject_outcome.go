package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// queueRejectOutcome tells the owner a draft was rejected, under the requirement
// id the draft or its file name gives (else the file name), once per file.
func (dr *Drafts) queueRejectOutcome(ctx context.Context, name string, raw []byte, reasons string) error {
	who := draftReqID(name, raw)
	if who == "" {
		who = name
	}
	var d struct{ Spec struct{ Title, Goal string } }
	_ = json.Unmarshal(raw, &d)
	msg := model.ReqLine(who, d.Spec.Title, d.Spec.Goal, 0, " intake 已拒绝："+bpapply.OutcomeReason(reasons)) + "\n你要做的：无需操作（写草稿的开发会话看 .err.txt 改好后重投）"
	return dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
		now := dr.d.Clock.Now().UTC().Format(timeLayout)
		// D-706: the window that filed it waits for the answer. The requirement
		// has no row, so the subject carries the id that names the project; a
		// draft without one reaches the owner only.
		if id := draftReqID(name, raw); model.ProjectOf(id) != "" {
			news := model.ReqLine(id, d.Spec.Title, d.Spec.Goal, 0, " intake 已拒绝："+bpapply.OutcomeReason(reasons)) +
				"\n全部原因见 inbox/rejected/" + name + ".err.txt，改好后重投。"
			if err := bpapply.QueueOutcome(ctx, tx, model.KindWindowNews, "", id+"/"+name, news, now); err != nil {
				return err
			}
		}
		return bpapply.QueueOutcome(ctx, tx, bpapply.KindOutcomeRejects, "", name, msg, now)
	})
}
