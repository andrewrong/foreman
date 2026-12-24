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
		return bpapply.QueueOutcome(ctx, tx, bpapply.KindOutcomeRejects, "", name, msg, dr.d.Clock.Now().UTC().Format(timeLayout))
	})
}
