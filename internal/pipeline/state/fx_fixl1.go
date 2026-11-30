package state

import (
	"fmt"
)

// fxFixHeldL1 (H07, requirement-level rescue retry) and fxFixStepL1 (S21,
// step-level) give an integrate step that an L1 failure sent to rescue a fix
// step instead of re-watching the same head (D-156, D-158): acceptance is the
// still-open check findings, guidance is the rescuer's, and the integrate step
// waits (reason=fix, S35). With no open check finding or a live fix step the
// step is left to the plain release.
func fxFixHeldL1(c *txc, _ string) error {
	rows, err := c.tx.QueryContext(c.ctx, `SELECT id, touches FROM steps WHERE req_id = ? AND type = 'integrate'
		AND state = 'waiting' AND reason = 'hold' AND resume_stage = 'check'`, c.req.id)
	if err != nil {
		return err
	}
	var held [][2]string
	for rows.Next() {
		var h [2]string
		if err := rows.Scan(&h[0], &h[1]); err != nil {
			rows.Close()
			return err
		}
		held = append(held, h)
	}
	rows.Close()
	for _, h := range held {
		if ok, err := c.fixForL1(h[0], h[1]); err != nil {
			return err
		} else if ok {
			if _, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET reason = 'fix', resume_stage = NULL, deadline = NULL WHERE id = ?`, h[0]); err != nil {
				return err
			}
		}
	}
	return nil
}

func fxFixStepL1(c *txc, _ string) error {
	if c.step == nil || c.step.typ != "integrate" {
		return nil
	}
	ok, err := c.fixForL1(c.step.id, jsonText(c.step.touches))
	if ok {
		c.step.state, c.step.reason, c.step.resume, c.step.dirty = "waiting", "fix", "", true
	}
	return err
}

// fixForL1 inserts the fix step for the open check findings of an integrate
// step and counts it; false when there is nothing to fix or a fix is live.
func (c *txc) fixForL1(integrateID, touches string) (bool, error) {
	var live int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM steps WHERE fix_for = ? AND state NOT IN ('done', 'dropped')`, integrateID).Scan(&live); err != nil || live > 0 {
		return false, err
	}
	rows, err := c.tx.QueryContext(c.ctx, `SELECT id, problem FROM findings
		WHERE scope = ? AND kind = 'check' AND status = 'open' ORDER BY CAST(SUBSTR(id, 2) AS INTEGER)`, integrateID)
	if err != nil {
		return false, err
	}
	var ids []string
	var problem string
	for rows.Next() {
		var id, p string
		if err := rows.Scan(&id, &p); err != nil {
			rows.Close()
			return false, err
		}
		if problem == "" {
			problem = p
		}
		ids = append(ids, id)
	}
	rows.Close()
	if len(ids) == 0 {
		return false, nil
	}
	if err := c.insertFix(integrateID, touches, ids, problem, c.ev.Guidance); err != nil {
		return false, err
	}
	m, _, err := c.counterMap("fix_steps")
	m["fix_steps"]++
	return true, err
}

// insertFix inserts a queued fix step for an integrate step.
func (c *txc) insertFix(integrateID, touches string, findings []string, problem, guidance string) error {
	var seq int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM steps WHERE req_id = ?`, c.req.id).Scan(&seq); err != nil {
		return err
	}
	_, err := c.tx.ExecContext(c.ctx, `INSERT INTO steps (id, req_id, seq, type, code_role, goal, acceptance,
		depends_on, touches, state, stage, deadline, counters, fix_for, guidance)
		VALUES (?, ?, ?, 'fix', 'coder', ?, ?, '[]', ?, 'queued', 'code', ?, '{}', ?, ?)`,
		fmt.Sprintf("%s/S%d", c.req.id, seq), c.req.id, seq, truncRunes(fmt.Sprintf("fix for %s: %s", integrateID, problem), 300),
		jsonText(findings), touches, fmtTime(c.now.Add(c.e.cfg.Deadlines.Queued)), integrateID, guidance)
	return err
}
