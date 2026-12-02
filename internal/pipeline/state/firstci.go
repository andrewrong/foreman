package state

// recordVerdict handles what an L1 verdict leaves on the requirement before
// the step moves: the close of an open fix loop and the first-round CI result.
func (c *txc) recordVerdict() error {
	if err := c.closeOnL1Pass(); err != nil {
		return err
	}
	return c.recordFirstCI()
}

// recordFirstCI keeps the first-round CI result of the requirement's pull
// request (D-194 2): the first L1 verdict that came from a CI run decides it,
// pass for l1_pass and fail for an l1_fail that carries CI timing. It is
// written once, in the transaction of the transition, and never changed by
// later rounds. An l1_fail without CI (a conflict, a stale head) says nothing
// about CI and leaves the field empty.
func (c *txc) recordFirstCI() error {
	if c.step == nil || c.step.typ != "integrate" {
		return nil
	}
	var v string
	switch {
	case c.ev.Name == "l1_pass":
		v = "pass"
	case c.ev.Name == "l1_fail" && c.ev.CI:
		v = "fail"
	default:
		return nil
	}
	_, err := c.tx.ExecContext(c.ctx, `UPDATE pull_requests SET first_ci = ? WHERE req_id = ? AND first_ci IS NULL`, v, c.step.reqID)
	return err
}
