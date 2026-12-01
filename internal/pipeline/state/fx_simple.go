package state

import (
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/andrewrong/foreman/internal/pipeline/state/decide"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// subjectStep is the step a step-level effect applies to: the transitioning
// step, or in a table B row the subject of the answered ask.
func (c *txc) subjectStep() (*stepRec, error) {
	if c.step != nil {
		return c.step, nil
	}
	if c.subj != nil {
		return c.subj, nil
	}
	if c.ask == nil {
		return nil, fmt.Errorf("no step in scope (no ask answered)")
	}
	s, err := loadStep(c.ctx, c.tx, c.ask.subject)
	if err != nil {
		return nil, fmt.Errorf("ask %s subject is not a step: %w", c.ask.id, err)
	}
	if s.reqID != c.req.id {
		return nil, fmt.Errorf("ask %s subject %s belongs to another requirement", c.ask.id, s.id)
	}
	c.subj = s
	return s, nil
}

// counterMap returns the map holding the named counter, its cap, and marks
// the owner row dirty.
func (c *txc) counterMap(name string) (m map[string]int, limit int, err error) {
	if l, ok := decide.StepCounterCap(name); ok {
		s, err := c.subjectStep()
		if err != nil {
			return nil, 0, fmt.Errorf("step counter %s: %w", name, err)
		}
		s.dirty = true
		return s.counters, l, nil
	}
	if l, ok := decide.ReqCounterCap(name); ok {
		c.req.dirty = true
		return c.req.counters, l, nil
	}
	return nil, 0, fmt.Errorf("unknown counter %q", name)
}

func fxInc(c *txc, arg string) error {
	m, _, err := c.counterMap(arg)
	if err != nil {
		return err
	}
	if arg == "det_errors" && !strings.HasPrefix(c.ev.ErrSig, DeterministicPrefix) {
		return nil // only a deterministic error counts towards the hold (D-193)
	}
	m[arg]++
	return nil
}

func fxGrantOne(c *txc, arg string) error {
	for _, name := range decide.SplitList(arg) {
		m, limit, err := c.counterMap(name)
		if err != nil {
			return err
		}
		m[name] = min(m[name], limit-1)
	}
	return nil
}

func fxReset(c *txc, arg string) error {
	names := decide.SplitList(arg)
	if arg == "ask.cause_counter" {
		if c.ask == nil {
			return nil // owner_retry with no open ask: nothing to clear
		}
		names = decide.SplitList(c.ask.cause)
	}
	for _, name := range names {
		if name == "budget" { // H4: resume adds one original budget
			c.req.budgetExt++
			c.req.dirty = true
			continue
		}
		if _, ok := decide.StepCounterCap(name); ok && c.step == nil && c.ask != nil && c.ask.subject == c.req.id {
			continue // step-level cause but the ask is about the requirement
		}
		m, _, err := c.counterMap(name)
		if err != nil {
			return err
		}
		m[name] = 0
		if name == "check_fail" && c.ev.Name == "check_pass" && c.step != nil {
			if err := c.closeFindings("check"); err != nil {
				return err
			}
		}
	}
	return nil
}

func fxSet(c *txc, arg string) error {
	field, val, ok := strings.Cut(arg, "=")
	if !ok {
		return fmt.Errorf("set: want <field>=<value>, got %q", arg)
	}
	switch field {
	case "parked":
		if val != "true" && val != "false" {
			return fmt.Errorf("set:parked=%s", val)
		}
		c.req.parked, c.req.dirty = val == "true", true
	case "last_reviewed_sha":
		if val != "head" {
			return fmt.Errorf("set:last_reviewed_sha=%s (only head)", val)
		}
		return c.setLastReviewed()
	default:
		return fmt.Errorf("set: unknown field %q", field)
	}
	return nil
}

// setLastReviewed writes E-STEP.last_reviewed_sha for a work step and
// E-PR.last_reviewed_sha for an integrate step.
func (c *txc) setLastReviewed() error {
	s := c.step
	if s == nil {
		return fmt.Errorf("set:last_reviewed_sha=head needs a step")
	}
	head := c.ev.Head
	if s.typ != "integrate" {
		if head == "" {
			return fmt.Errorf("event %s carries no head sha", c.ev.Name)
		}
		s.lastReviewed, s.dirty = head, true
		if c.ev.Name == "review_approve" {
			return c.closeFindings("review")
		}
		return nil
	}
	if _, err := c.tx.ExecContext(c.ctx, `INSERT INTO pull_requests (req_id, head_branch) VALUES (?, ?)
		ON CONFLICT (req_id) DO NOTHING`, c.req.id, c.req.branch); err != nil {
		return err
	}
	if head == "" {
		var h sql.NullString
		if err := c.tx.QueryRowContext(c.ctx, `SELECT head_sha FROM pull_requests WHERE req_id = ?`, c.req.id).Scan(&h); err != nil {
			return err
		}
		head = h.String
	}
	if head == "" {
		return fmt.Errorf("event %s carries no head sha and the pull request has none", c.ev.Name)
	}
	_, err := c.tx.ExecContext(c.ctx, `UPDATE pull_requests SET last_reviewed_sha = ? WHERE req_id = ?`, head, c.req.id)
	return err
}

// approveGuardrail writes E-PR.guardrail_approved_sha: the head the event
// names, else the head the pull request row holds.
func (c *txc) approveGuardrail() error {
	head := c.ev.Head
	if head == "" {
		var h sql.NullString
		if err := c.tx.QueryRowContext(c.ctx, `SELECT head_sha FROM pull_requests WHERE req_id = ?`, c.req.id).Scan(&h); err != nil {
			return fmt.Errorf("grant_access: no pull request to approve: %w", err)
		}
		head = h.String
	}
	if head == "" {
		return fmt.Errorf("grant_access: the pull request has no head sha to approve")
	}
	_, err := c.tx.ExecContext(c.ctx, `UPDATE pull_requests SET guardrail_approved_sha = ? WHERE req_id = ?`, head, c.req.id)
	return err
}

func fxRecordResumeStage(c *txc, _ string) error {
	if c.step == nil {
		return fmt.Errorf("record_resume_stage needs a step")
	}
	if c.out.HoldRewritten {
		c.step.resume = c.out.To.ResumeStage
	} else {
		c.step.resume = c.prevStage
	}
	c.step.dirty = true
	return nil
}

func fxExtendDeadline(c *txc, arg string) error {
	if c.step == nil || c.inReq { // requirement level (H18): the hold deadline
		dur := c.e.cfg.Deadlines.Parked
		if arg != "" {
			d, err := decide.ParseDays(arg)
			if err != nil {
				return err
			}
			dur = d
		}
		c.req.holdDeadline, c.req.dirty = fmtTime(c.now.Add(dur)), true
		return nil
	}
	c.step.deadline, c.step.dirty = c.deadlineFor(c.step), true
	return nil
}

func (c *txc) enqueue(kind, subject, message string) error {
	_, err := c.tx.ExecContext(c.ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at)
		VALUES (?, ?, ?, ?, ?)`, kind, c.req.id, subject, message, fmtTime(c.now))
	return err
}

func (c *txc) subjectID() string {
	if c.step != nil {
		return c.step.id
	}
	return c.req.id
}

func fxAlertStarved(c *txc, _ string) error {
	if c.step == nil {
		return fmt.Errorf("alert_starved needs a step")
	}
	since := fmtTime(c.now.Add(-c.e.cfg.Deadlines.StarvedAlert))
	var n int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM notify_queue
		WHERE kind = 'starved' AND subject = ? AND created_at > ?`, c.step.id, since).Scan(&n); err != nil {
		return err
	}
	if n > 0 {
		return nil // at most one alert per step per window
	}
	return c.enqueue("starved", c.step.id, fmt.Sprintf("步骤 %s（需求 %s）已排队超过 %s 仍未派发", c.step.id, c.req.id, c.e.cfg.Deadlines.Queued))
}

// fxRemindOwner queues one Chinese reminder that the requirement still waits
// for the owner (H17, H18; D-153). An owner hold's deadline is cleared, so the
// reminder is sent once; extend_deadline of the parked row sets the next one.
func fxRemindOwner(c *txc, _ string) error {
	if c.req.hold == HoldOwner {
		c.req.holdDeadline, c.req.dirty = "", true
	}
	// An open ask of a technical hold (H5, H7) is for the development session,
	// never the owner's Telegram (D-110 2): no reminder is queued for it.
	var dev int
	if err := c.tx.QueryRowContext(c.ctx, `SELECT COUNT(*) FROM asks WHERE req_id = ? AND status = 'open' AND h_item IN `+model.DevHoldsSQL(), c.req.id).Scan(&dev); err != nil || dev > 0 {
		return err
	}
	return c.enqueue("notify", c.req.id, fmt.Sprintf("需求 %s 还在等你的回答（已等待 %s 以上）；回答前它保持暂停，不会被自动放弃", c.req.id, c.e.cfg.Deadlines.AskReminder))
}

// fxNoticeHold tells the owner in Chinese that a step was held (H7). A
// technical hold has no Telegram ask (D-110 2), so this is the only message.
func fxNoticeHold(c *txc, _ string) error {
	if c.step == nil {
		return fmt.Errorf("notice_hold needs a step")
	}
	why := "基础设施故障重试已到上限"
	if c.ev.Name == "deadline_passed" && c.step.reason == "access" {
		why = "访问申请超时没有结果"
	}
	if c.ev.Name == "tick_error" && c.ev.Detail != "" { // the repeated handler error ends here (D-193)
		detail := []rune(c.ev.Detail)
		if len(detail) > 120 {
			detail = append(detail[:120], '…')
		}
		why = fmt.Sprintf("同一错误「%s」重复出现，已重试到上限，合并名额与租约已释放", string(detail))
		if n := c.step.counters["det_errors"] + 1; strings.HasPrefix(c.ev.ErrSig, DeterministicPrefix) { // this event is the one past the stored count
			why = fmt.Sprintf("同一错误「%s」已连续出现 %d 次，不再重试，合并名额与租约已释放", string(detail), n)
		}
	}
	return c.enqueue("hold_notice", c.step.id, fmt.Sprintf("步骤 %s（需求 %s）已暂停：%s。修复后用 foreman resume %s 继续", c.step.id, c.req.id, why, c.req.id))
}

func fxNotify(c *txc, _ string) error {
	return c.enqueue("notify", c.subjectID(), fmt.Sprintf("%s: %s", c.rowID, c.ev.Name))
}

func fxInjectDenial(c *txc, _ string) error {
	s, err := c.subjectStep()
	if err != nil {
		return err
	}
	text := c.ev.Detail
	if text == "" {
		text = "access denied"
		if c.ev.Resource != "" {
			text += ": " + c.ev.Resource
		}
	}
	s.denial, s.dirty = text, true
	return nil
}

func fxInjectGuidance(c *txc, _ string) error {
	g := c.ev.Guidance
	if n := utf8.RuneCountInString(g); n == 0 || n > 1000 {
		return fmt.Errorf("guidance must be 1..1000 characters, got %d", n)
	}
	if c.step != nil { // S21: the step the rescuer decided about
		c.step.guidance, c.step.dirty = g, true
		return nil
	}
	// H07: every step of the requirement that the release brings back.
	_, err := c.tx.ExecContext(c.ctx, `UPDATE steps SET guidance = ?
		WHERE req_id = ? AND state = 'waiting' AND reason = 'hold'`, g, c.req.id)
	return err
}

func fxGrantAccess(c *txc, _ string) error {
	s, err := c.subjectStep()
	if err != nil {
		return err
	}
	if s.typ == "integrate" {
		// An integrate step asks H6 only through S47 (guardrail_hit): the grant
		// approves the PR's current head (E-PR.guardrail_approved_sha), so the
		// merge goes ahead and a new head asks again.
		return c.approveGuardrail()
	}
	if c.ev.Resource == "" {
		return fmt.Errorf("grant_access: event carries no resource")
	}
	if !slices.Contains(s.grants, c.ev.Resource) {
		s.grants = append(s.grants, c.ev.Resource)
	}
	s.dirty = true
	return nil
}

func fxAppendPlannerInput(c *txc, _ string) error {
	c.req.plannerInput = append(c.req.plannerInput, c.triggerText())
	c.req.dirty = true
	return nil
}

func fxAppendRescuerInput(c *txc, _ string) error {
	c.req.rescuerInput = append(c.req.rescuerInput, c.triggerText())
	c.req.dirty = true
	return nil
}

// triggerText is the reason recorded in planner/rescuer input.
func (c *txc) triggerText() string {
	if c.ev.Detail != "" {
		return c.ev.Detail
	}
	if c.step != nil {
		return fmt.Sprintf("%s on %s (%s)", c.ev.Name, c.step.id, c.out.RowID)
	}
	return c.ev.Name
}

func fxReleaseSessionRepo(c *txc, _ string) error {
	c.req.sessionRepoState, c.req.dirty = "releasing", true
	return nil
}
