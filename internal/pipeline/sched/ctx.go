package sched

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// contextInput gathers the PF-CTX inputs of a step from the database.
func (s *Scheduler) contextInput(ctx context.Context, st stepRow, req reqRow, role string) (Brief, error) {
	in := Brief{Role: role, Constitution: s.d.Constitution, Goal: req.Spec.Goal, Boundaries: req.Spec.Boundaries,
		StepID: st.ID, StepGoal: st.Goal}
	ears := map[string]string{}
	for _, a := range req.Spec.Outcome {
		in.Outcome = append(in.Outcome, Acc{ID: a.ID, EARS: a.EARS})
		ears[a.ID] = a.EARS
	}
	for _, id := range st.Acceptance {
		in.StepAcceptance = append(in.StepAcceptance, Acc{ID: id, EARS: ears[id]})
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
	if role == RoleReviewer {
		s.fillPacket(ctx, st, req, &in)
		in.Checks = checksText(req, st)
		return in, nil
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
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(guidance, '') FROM steps WHERE id = ?`, st.ID).Scan(&in.Guidance)
	})
	return in, err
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

// diff is the step's change since the requirement started, read from the head
// the check stage fetched. An unreadable diff is empty: the reviewer then
// reads the repository.
func (s *Scheduler) diff(ctx context.Context, st stepRow, req reqRow) string {
	p, spec, err := s.diffSpec(ctx, st, req)
	if err != nil {
		return ""
	}
	return p.Workspace.Diff(ctx, spec)
}

// fillPacket puts the review packet into the brief (D-155): the diff with the
// widest context that fits, the stat and the symbol usages when the workspace
// can build them, else the plain diff.
func (s *Scheduler) fillPacket(ctx context.Context, st stepRow, req reqRow, in *Brief) {
	p, spec, err := s.diffSpec(ctx, st, req)
	if err != nil {
		return
	}
	if pk, ok := p.Workspace.(Packeter); ok {
		if r := pk.Packet(ctx, spec); r.Diff != "" {
			in.Diff, in.Stat, in.DiffMode, in.Refs = r.Diff, r.Stat, r.Mode, r.Refs
			return
		}
	}
	in.Diff = p.Workspace.Diff(ctx, spec)
}

// checksText says what the program already proved (a review runs only after
// the check stage passed on this head) and how each acceptance item of the
// step is verified.
func checksText(req reqRow, st stepRow) string {
	var b strings.Builder
	b.WriteString("Lint, build and tests (L0) passed on this head before this review; do not run them again.\n")
	for _, a := range req.Spec.Outcome {
		for _, id := range st.Acceptance {
			if a.ID == id {
				fmt.Fprintf(&b, "- %s verify: %s %s\n", a.ID, a.Verify, a.VerifyDetail)
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func (s *Scheduler) diffSpec(ctx context.Context, st stepRow, req reqRow) (*Project, DiffSpec, error) {
	spec := DiffSpec{StepID: st.ID, Base: st.LastReviewed}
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
