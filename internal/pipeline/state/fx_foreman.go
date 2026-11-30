package state

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state/failures"
	"github.com/andrewrong/foreman/internal/privguard"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// The foreman-defect hold (D-138 2): a requirement whose blocker lies in what
// foreman controls waits for a foreman fix instead of burning retries.

// Limits of the session text kept in a foreman defect (protocol-run.yaml
// PF-RESULT foreman_defect), in characters.
const (
	maxDefectReason     = 300
	maxDefectEvidence   = 500
	maxDefectWorkaround = 300
)

// cleanDefect redacts (C-09) and cuts the session-written text of a defect.
func cleanDefect(d model.ForemanDefect) model.ForemanDefect {
	one := func(s string, n int) string {
		return truncRunes(strings.Join(strings.Fields(privguard.Redact(s)), " "), n)
	}
	return model.ForemanDefect{Reason: one(d.Reason, maxDefectReason), Evidence: one(d.Evidence, maxDefectEvidence),
		Workaround: one(d.Workaround, maxDefectWorkaround)}
}

// defectSignature is the signature the defect is recognised by when it comes
// back: that of the failure being handled, else that of the requirement's
// latest recorded check failure, else that of the reason text.
func (c *txc) defectSignature(d model.ForemanDefect) (string, error) {
	if c.failSig != "" {
		return c.failSig, nil
	}
	fails, err := failures.Of(c.ctx, c.tx, c.req.id)
	if err != nil {
		return "", err
	}
	if n := len(fails); n > 0 {
		return fails[n-1].Signature, nil
	}
	return FailureSignature(nil, d.Reason), nil
}

// fxRecordForemanDefect writes E-REQ.foreman_defect and prepares the
// structured ask (category F) the next create_owner_ask effect inserts. The
// defect is the event's; a failure that came back after a resume (repeat=held)
// carries none and keeps the one on record.
func fxRecordForemanDefect(c *txc, _ string) error {
	prev := c.req.foreman
	var d model.ForemanDefect
	switch {
	case c.ev.Defect != nil:
		d = cleanDefect(*c.ev.Defect)
	case prev != nil:
		d = prev.ForemanDefect
	default:
		d = cleanDefect(model.ForemanDefect{Reason: c.triggerText()})
	}
	sig, err := c.defectSignature(d)
	if err != nil {
		return err
	}
	h := model.ForemanHold{ForemanDefect: d, Signature: sig, Count: 1}
	if prev != nil {
		h.Count = prev.Count + 1
		h.Again = prev.Resumed && prev.Signature == sig
	}
	c.req.foreman, c.req.dirty = &h, true
	c.ev.Ask = foremanAsk(c.req.id, h)
	return nil
}

// foremanAsk is the structured owner question of the hold (D-134, category F):
// wait for the fix (recommended, the default), drop the requirement, and
// continue with the workaround only when the session gave one.
func foremanAsk(reqID string, h model.ForemanHold) *AskContent {
	situation := h.Reason
	if h.Again {
		situation = "上次修复没有解决。" + situation
	}
	opts := []AskOption{
		{ID: "wait", Label: "等 foreman 修复", Effect: "需求保持暂停，不耗费用；foremand 新版本启动后自动恢复一次"},
		{ID: "drop", Label: "放弃该需求", Effect: "需求结束，已完成的改动不会合并"},
	}
	if h.Workaround != "" {
		opts = append(opts, AskOption{ID: "workaround", Label: "按绕过办法继续",
			Effect: truncRunes("按会话给出的办法恢复派发：", model.AskEffectMax/2) + truncRunes(h.Workaround, model.AskEffectMax/2)})
	}
	a := &AskContent{Category: "F", Title: truncRunes("foreman 缺陷：需求 "+reqID+" 已暂停", model.AskTitleMax),
		Situation: truncRunes(situation, model.AskSituationMax), Options: opts, Recommended: "wait",
		What:    "需求 " + reqID + " 被 foreman 自身的缺陷挡住，任何开发会话都改不了",
		Changes: "暂停期间不派发会话，不消耗重试与费用", Checked: "会话的 foreman_defect 报告"}
	if h.Evidence != "" {
		a.Facts = []AskFact{{Text: h.Evidence, Source: "会话 result.json foreman_defect.evidence"}}
	}
	return a
}

// fxMarkForemanResumed notes that a new foremand version resumed the hold: if
// the same failure signature comes back, the requirement returns to the hold.
func fxMarkForemanResumed(c *txc, _ string) error {
	if f := c.req.foreman; f != nil {
		f.Resumed, c.req.dirty = true, true
	}
	return nil
}

// fxInjectWorkaround gives the steps the hold released the workaround the
// session found, as guidance for their next Run.
func fxInjectWorkaround(c *txc, _ string) error {
	f := c.req.foreman
	if f == nil || f.Workaround == "" {
		return fmt.Errorf("inject_workaround: no workaround on record for %s", c.req.id)
	}
	_, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET guidance = ?
		WHERE req_id = ? AND state = 'waiting' AND reason = 'hold'`, "Workaround for a foreman defect: "+f.Workaround, c.req.id)
	return err
}

// foremanJSON is the stored form of requirements.foreman_defect, NULL when the
// requirement never had a foreman defect.
func foremanJSON(h *model.ForemanHold) any {
	if h == nil {
		return nil
	}
	raw, err := json.Marshal(h)
	if err != nil {
		panic(fmt.Sprintf("state: marshal foreman hold: %v", err))
	}
	return string(raw)
}
