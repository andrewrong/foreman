package state

import (
	"encoding/json"
	"fmt"
)

// fxFixHeldL1 is the retry of a requirement-level rescue (H07) for an
// integrate step that was held by an L1 failure (D-156). Releasing that step
// would only re-watch the same head: nothing changed the code, so the same CI
// failure comes back. Instead the step gets a fix step whose acceptance is the
// still-open check findings and whose guidance is the rescuer's, and the
// integrate step waits for it (reason=fix, S35 on fix_done). Held steps
// without an open check finding, or that already have a live fix step, are
// left to release_steps.
func fxFixHeldL1(c *txc, _ string) error {
	rows, err := c.tx.QueryContext(c.ctx, `SELECT id, touches FROM steps
		WHERE req_id = ? AND type = 'integrate' AND state = 'waiting' AND reason = 'hold' AND resume_stage = 'check'`, c.req.id)
	if err != nil {
		return err
	}
	type held struct{ id, touches string }
	var steps []held
	for rows.Next() {
		var h held
		if err := rows.Scan(&h.id, &h.touches); err != nil {
			rows.Close()
			return err
		}
		steps = append(steps, h)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, h := range steps {
		if err := c.fixForHeldL1(h.id, h.touches); err != nil {
			return err
		}
	}
	return nil
}

func (c *txc) fixForHeldL1(integrateID, touches string) error {
	var live int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM steps WHERE fix_for = ? AND state NOT IN ('done', 'dropped')`, integrateID).Scan(&live); err != nil || live > 0 {
		return err
	}
	rows, err := c.tx.QueryContext(c.ctx, `SELECT id, problem FROM findings
		WHERE scope = ? AND kind = 'check' AND status = 'open' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, integrateID)
	if err != nil {
		return err
	}
	var ids []string
	var problem string
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return err
		}
		if len(ids) == 0 {
			problem = p
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(ids) == 0 {
		return nil // not an L1 failure: a plain release re-runs what was interrupted
	}
	var seq int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM steps WHERE req_id = ?`, c.req.id).Scan(&seq); err != nil {
		return err
	}
	acceptance, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	goal := truncRunes(fmt.Sprintf("fix for %s: %s", integrateID, problem), 300)
	_, err = c.tx.ExecContext(c.ctx, `INSERT INTO steps (id, req_id, seq, type, code_role, goal, acceptance,
		depends_on, touches, state, stage, deadline, counters, fix_for, guidance)
		VALUES (?, ?, ?, 'fix', 'coder', ?, ?, '[]', ?, 'queued', 'code', ?, '{}', ?, ?)`,
		fmt.Sprintf("%s/S%d", c.req.id, seq), c.req.id, seq, goal, string(acceptance), touches,
		fmtTime(c.now.Add(c.e.cfg.Deadlines.Queued)), integrateID, c.ev.Guidance)
	if err != nil {
		return err
	}
	if _, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET reason = 'fix', resume_stage = NULL, deadline = NULL WHERE id = ?`, integrateID); err != nil {
		return err
	}
	m, _, err := c.counterMap("fix_steps")
	if err != nil {
		return err
	}
	m["fix_steps"]++
	return nil
}
