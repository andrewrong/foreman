package state

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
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
	c.ev.Ask = decide.ForemanAsk(c.req.id, h)
	return nil
}

// fxMarkForemanResumed notes that a new foremand version resumed the hold: if
// the same failure signature comes back, the requirement returns to the hold.
//
// The coder steps the hold keeps get guidance saying so: the check finding in
// their context is older than the fix, so the session must not report the
// defect again from it; finishing ok on the unchanged HEAD runs check again.
func fxMarkForemanResumed(c *txc, _ string) error {
	f := c.req.foreman
	if f == nil {
		return nil
	}
	f.Resumed, c.req.dirty = true, true
	g := "A new foreman version was deployed after this defect was reported (" + truncRunes(f.Reason, maxDefectReason) +
		"). Findings shown below may predate it: do not report this defect again from an old finding. " +
		"If the work already committed on the branch is complete, finish with status ok and list the current HEAD " +
		"in commits, so that the check runs again; report a foreman defect only if the problem happens in this run."
	_, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET guidance = ?
		WHERE req_id = ? AND state = 'waiting' AND reason = 'hold' AND type IN ('build', 'find_cause', 'fix')`, g, c.req.id)
	return err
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
