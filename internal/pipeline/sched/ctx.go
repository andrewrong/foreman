package sched

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// contextInput gathers the PF-CTX inputs of a step from the database.
func (s *Scheduler) contextInput(ctx context.Context, st stepRow, req reqRow, role string) (Brief, error) {
	in := Brief{Role: role, Constitution: s.d.Constitution, Goal: req.Spec.Goal, Boundaries: req.Spec.Boundaries, Change: req.Spec.Change, StepID: st.ID, StepGoal: st.Goal}
	in.Assumptions = req.Spec.Assumptions
	for _, i := range req.Spec.Inputs {
		in.Inputs = append(in.Inputs, InputSample{Name: i.Name, Kind: i.Kind, Source: i.Source, CapturedAt: i.CapturedAt, Sample: i.Sample, Unavailable: i.SampleUnavailable})
	}
	for _, d := range req.Spec.Design {
		in.Design = append(in.Design, DesignFile{Req: req.ID, Name: d.Name(), Note: d.Note})
	}
	in.ReqKind = "feature"
	if req.Spec.Bug != nil {
		in.ReqKind = "bug"
		if role != RoleReviewer {
			b := req.Spec.Bug
			in.Bug = &BugInfo{Observed: b.Observed, Expected: b.Expected, Repro: b.Repro, Cause: b.Cause}
		}
	}
	accs := map[string]model.Acceptance{}
	for _, a := range req.Spec.Outcome {
		in.Outcome = append(in.Outcome, Acc{ID: a.ID, EARS: a.EARS})
		accs[a.ID] = a
	}
	for _, id := range st.Acceptance {
		a := accs[id]
		in.StepAcceptance = append(in.StepAcceptance, StepAcc{ID: id, EARS: a.EARS, Verify: string(a.Verify), VerifyDetail: a.VerifyDetail})
	}
	all, err := s.stepsOf(ctx, st.ReqID)
	if err != nil {
		return in, err
	}
	for _, o := range all {
		if o.ID != st.ID {
			in.Others = append(in.Others, StepLine{ID: o.ID, Type: o.Type, Goal: firstLine(o.Goal), State: o.State})
		}
	}
	if in.OpenFindings, err = s.openReviewFindings(ctx, st.ID); err != nil {
		return in, err
	}
	if st.Type == "fix" {
		if err := s.fixContext(ctx, st, &in); err != nil {
			return in, err
		}
	}
	if in.Hint, err = s.silentHint(ctx, st.ID); err != nil {
		return in, err
	}
	if in.Guidance, err = s.guidanceOf(ctx, st); err != nil { // D-594: the reviewer judges against the same decision
		return in, err
	}
	if role == RoleReviewer {
		s.fillPacket(ctx, st, req, &in)
		in.Checks = rows.ChecksText(req, st)
		in.RedGreenWarning, err = s.redGreenWarning(ctx, st.ReqID)
		return in, err
	}
	tests, tail, ok, err := s.lastCheckFailure(ctx, st.ID)
	if err != nil {
		return in, err
	}
	if ok {
		if in.LastFailure, err = s.failureOf(ctx, st.ReqID, tests, tail); err != nil {
			return in, err
		}
	}
	if in.Attempts, err = s.priorAttempts(ctx, st.ID); err != nil {
		return in, err
	}
	if in.Prereqs, err = s.mergedPrereqs(ctx, st.ReqID); err != nil {
		return in, err
	}
	if in.Handoff, err = s.repairHandoff(ctx, st, req); err != nil {
		return in, err
	}
	return in, nil
}

// guidanceOf is the guidance of the step's next Run, read by coder and reviewer
// alike (D-594).
func (s *Scheduler) guidanceOf(ctx context.Context, st stepRow) (g string, err error) {
	// D-439: guidance is the --reason of the requirement's latest answered ask, so a
	// later answer without a reason replaces it. D-441: a `foreman continue
	// --reason` competes on the same time line; the newest of the two wins.
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE((SELECT guidance FROM steps WHERE id = ?1),
			(SELECT guidance FROM (
				SELECT guidance, sent_at AS at, 0 AS pri, length(id) AS n, id FROM asks WHERE req_id = ?2 AND status = 'answered'
				UNION ALL SELECT guidance, guidance_at, 1, 0, id FROM requirements WHERE id = ?2 AND guidance IS NOT NULL
			) ORDER BY at DESC, pri DESC, n DESC, id DESC LIMIT 1), '')`,
			st.ID, st.ReqID).Scan(&g)
	})
	return g, err
}

// silentHint is the note of the step's latest ended Run when that Run was
// ended for going silent (D-141 2); empty otherwise.
func (s *Scheduler) silentHint(ctx context.Context, stepID string) (hint string, err error) {
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT COALESCE(note, '') FROM runs WHERE step_id = ? AND status = 'ended'
			ORDER BY LENGTH(id) DESC, id DESC LIMIT 1`, stepID).Scan(&hint)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	if !strings.HasPrefix(hint, SilentNotePrefix) {
		hint = ""
	}
	return hint, err
}

// redGreenWarning is the red-green warning in the note of the requirement's
// latest ended check Run, one entry per line; nil when it proved or did not run.
func (s *Scheduler) redGreenWarning(ctx context.Context, reqID string) (lines []string, err error) {
	var note string
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		e := tx.QueryRowContext(ctx, `SELECT COALESCE(note, '') FROM runs WHERE req_id = ? AND role = 'check' AND status = 'ended'
			ORDER BY LENGTH(id) DESC, id DESC LIMIT 1`, reqID).Scan(&note)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		return e
	})
	for _, l := range strings.Split(note, "\n") {
		if strings.HasPrefix(l, model.RedGreenWarning) || strings.HasPrefix(l, model.NoRedLine) {
			lines = append(lines, l)
		}
	}
	return lines, err
}

// fillPacket puts the review packet (D-155) into the brief, else the plain diff.
func (s *Scheduler) fillPacket(ctx context.Context, st stepRow, req reqRow, in *Brief) {
	p, spec, err := s.diffSpec(ctx, st, req)
	if err != nil {
		return
	}
	if pk, ok := p.Workspace.(Packeter); ok {
		if r := pk.Packet(ctx, spec); r.DiffBytes > 0 || r.Diff != "" {
			in.Diff, in.Stat, in.Truncated, in.Omitted, in.DiffBytes, in.Range, in.Uncovered, in.Guarded = r.Diff, r.Stat, r.Truncated, r.Omitted, r.DiffBytes, r.Range, r.Uncovered, r.Guarded
			return
		}
	}
	in.Diff = p.Workspace.Diff(ctx, spec)
}

func (s *Scheduler) diffSpec(ctx context.Context, st stepRow, req reqRow) (*Project, DiffSpec, error) {
	spec := DiffSpec{StepID: st.ID, Base: st.LastReviewed, Items: st.Acceptance}
	if st.Type == "integrate" {
		// The integrate step's review reads the pull request: its branch,
		// since E-PR.last_reviewed_sha (the increment after update-branch, S46).
		spec.Branch = req.Branch
		if row, err := s.loadPRRow(ctx, req.ID); err == nil && row.LastReviewed != "" {
			spec.Base = row.LastReviewed
		}
	}
	p, err := s.pjOf(req.ID)
	return p, spec, err
}
