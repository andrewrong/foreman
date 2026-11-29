package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// RoleIntake is the role of the Runs of the intake stage.
const RoleIntake = "intake"

// intake is the scheduler phase of the owner's conversation (D-098): it starts
// one intake Run for every draft that has owner messages nobody answered and no
// Run in flight (so messages that arrive during a Run wait and merge into the
// next one, ④), then drives every pending or running intake Run. Without the
// stage or the reply channel it does nothing.
func (s *Scheduler) intake(ctx context.Context) (bool, error) {
	reply := s.replier()
	if !s.anyIntake() || reply == nil {
		return false, nil
	}
	started, err := s.startIntakeRuns(ctx)
	if err != nil {
		return started, err
	}
	var runs []runRow
	var reqIDs []string
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, role, status, COALESCE(model, ''), req_id FROM runs
			WHERE role = 'intake' AND status IN ('pending', 'running') ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r runRow
			var req string
			if err := rows.Scan(&r.ID, &r.Role, &r.Status, &r.Model, &req); err != nil {
				return err
			}
			if s.serves(req) {
				runs, reqIDs = append(runs, r), append(reqIDs, req)
			}
		}
		return rows.Err()
	})
	progressed := started
	for i := 0; err == nil && i < len(runs); i++ {
		var did bool
		if did, err = s.reconcileIntake(ctx, runs[i], reqIDs[i], reply); err != nil {
			err = fmt.Errorf("sched: intake run %s of %s: %w", runs[i].ID, reqIDs[i], err)
		}
		progressed = progressed || did
	}
	return progressed, err
}

// startIntakeRuns creates the pending Run of each draft with unanswered owner
// turns. reading records the newest turn the Run will read: it is what
// becomes answered when the Run's results are stored.
func (s *Scheduler) startIntakeRuns(ctx context.Context) (bool, error) {
	type todo struct {
		reqID   string
		size    model.Size
		reading int
	}
	var list []todo
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT d.req_id, r.size,
				(SELECT MAX(seq) FROM intake_turns t WHERE t.req_id = d.req_id AND t.speaker = 'owner')
			FROM intake_drafts d JOIN requirements r ON r.id = d.req_id
			WHERE d.cancelled = 0 AND r.status = 'draft'
			  AND EXISTS (SELECT 1 FROM intake_turns t WHERE t.req_id = d.req_id AND t.speaker = 'owner' AND t.seq > d.answered)
			  AND NOT EXISTS (SELECT 1 FROM runs u WHERE u.req_id = d.req_id AND u.role = 'intake' AND u.status IN ('pending', 'running', 'killing'))
			ORDER BY d.touched_at, d.req_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t todo
			if err := rows.Scan(&t.reqID, &t.size, &t.reading); err != nil {
				return err
			}
			if p := s.pj(t.reqID); p != nil && p.Intake != nil {
				list = append(list, t)
			}
		}
		return rows.Err()
	})
	for i, t := range list {
		if err != nil {
			return i > 0, err
		}
		err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET reading = ? WHERE req_id = ?`, t.reading, t.reqID)
			return err
		})
		if err == nil {
			_, err = s.d.Engine.StartIntakeRun(ctx, s.d.DB, t.reqID, s.intakeModel(t.size))
		}
	}
	return len(list) > 0, err
}

func (s *Scheduler) intakeModel(size model.Size) string {
	if s.d.IntakeModel == nil {
		return ""
	}
	return s.d.IntakeModel(size)
}

// reconcileIntake runs the reconciler action of one intake Run: lease, a
// throwaway copy of the project, the session, then the stored draft and the
// reply to the owner. The copy is never fetched back, so whatever the session
// writes there is lost with it.
func (s *Scheduler) reconcileIntake(ctx context.Context, run runRow, reqID string, reply Replier) (bool, error) {
	d, err := s.loadDraft(ctx, reqID)
	if err != nil {
		return false, err
	}
	if d.Cancelled || d.Status != string(model.StatusDraft) {
		return true, s.discardIntake(ctx, run, reqID)
	}
	p, err := s.pjOf(reqID)
	if err != nil {
		return false, err
	}
	if p.Intake == nil {
		return false, nil
	}
	if err := s.markRunning(ctx, run.ID); err != nil {
		return false, err
	}
	lease := s.peekLease(run.ID)
	if lease == nil {
		dec, err := s.d.Gate.Acquire(ctx, gate.Demand{
			Items:    []gate.Item{{Resource: "local/slots/session", Amount: 1}},
			Priority: priorityOf("P2"),
			Caller:   gate.Caller{Project: p.Name, RequirementID: reqID, Stage: RoleIntake, Role: RoleIntake},
		})
		if err != nil || !dec.Allowed() {
			return true, err
		}
		lease = dec.Lease
		s.hold(run.ID, lease)
		if err := s.saveReserved(ctx, run.ID, lease); err != nil {
			return true, err
		}
	}
	copyDir := filepath.Join(s.d.Home, "projects", p.Name, "sessions", "intake-"+run.ID)
	repo := copyDir
	if _, err := os.Stat(copyDir); err != nil {
		if repo, err = p.Workspace.CreateSessionRepo(ctx, reqID, copyDir); err != nil {
			return true, err
		}
	}
	in, err := s.intakeInput(ctx, run, d)
	if err != nil {
		return true, err
	}
	job := SessionJob{RunID: run.ID, Role: RoleIntake, Model: run.Model, RunDir: s.runDir(run.ID), SessionRepo: repo, Intake: &in, Lease: lease}
	ev, done, err := s.driveSession(ctx, p.Intake, job)
	if err != nil || !done {
		return true, err
	}
	if err := s.finishIntake(ctx, run, d, ev, reply); err != nil {
		return true, err
	}
	if err := s.settle(ctx, s.takeLease(run.ID)); err != nil {
		return true, err
	}
	if err := os.RemoveAll(copyDir); err != nil {
		return true, err
	}
	return true, recover.RemoveRunDir(s.d.Home, run.ID)
}

// discardIntake ends the Run of a draft that was cancelled or submitted while
// it waited or ran: a live session is killed and nothing is stored or sent.
func (s *Scheduler) discardIntake(ctx context.Context, run runRow, reqID string) error {
	if _, err := s.d.Procs.KillRun(s.runDir(run.ID)); err != nil {
		return err
	}
	if err := s.endRun(ctx, run.ID, model.Event{}); err != nil {
		return err
	}
	if err := s.settle(ctx, s.takeLease(run.ID)); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(s.d.Home, "projects", s.nameOf(reqID), "sessions", "intake-"+run.ID)); err != nil {
		return err
	}
	return recover.RemoveRunDir(s.d.Home, run.ID)
}

func (s *Scheduler) loadDraft(ctx context.Context, reqID string) (d draftRow, err error) {
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		d, err = scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM intake_drafts d JOIN requirements r ON r.id = d.req_id WHERE d.req_id = ?`, reqID))
		return err
	})
	return d, err
}

// intakeInput gathers what the session is told (PI-1): the draft and the
// conversation as the database has them.
func (s *Scheduler) intakeInput(ctx context.Context, run runRow, d draftRow) (model.IntakeInput, error) {
	in := model.IntakeInput{RunID: run.ID, Constitution: s.d.Constitution, Project: s.nameOf(d.ReqID), ReqID: d.ReqID,
		Draft: d.Doc, Problems: d.Problems}
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT seq, speaker, text FROM intake_turns WHERE req_id = ? ORDER BY seq`, d.ReqID)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var t model.IntakeTurn
			if err := rows.Scan(&t.Seq, &t.Speaker, &t.Text); err != nil {
				return err
			}
			t.New = t.Speaker == model.SpeakerOwner && t.Seq > d.Answered && t.Seq <= d.Reading
			in.Turns = append(in.Turns, t)
		}
		return rows.Err()
	})
	return in, err
}

// finishIntake stores what the Run left, sends the owner's reply and ends the
// Run. Storing comes first and is skipped when it already happened for this
// Run (applied_run): a send that failed is retried on the next Tick by
// collecting again, and the owner may then see the reply twice, never lose it.
func (s *Scheduler) finishIntake(ctx context.Context, run runRow, d draftRow, ev model.Event, reply Replier) error {
	text, out := intakeFailureText(ev), ev.Intake
	if out != nil {
		text = out.Reply
	}
	if d.AppliedRun != run.ID {
		if err := s.applyIntake(ctx, run, d, ev); err != nil {
			return err
		}
	}
	r := IntakeReply{ReqID: d.ReqID, Text: text}
	if out != nil && out.Submittable {
		r.RunID = run.ID
	}
	if err := reply.Reply(ctx, r); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	return s.endRun(ctx, run.ID, ev)
}

// intakeFailureText is the reply when the session left nothing usable.
func intakeFailureText(ev model.Event) string {
	return "I could not answer this time (" + firstLine(ev.Detail) + "). Send your message again and I will retry."
}

// applyIntake stores the draft, the reply turn and the verdict in one go:
// the draft goes through state (C-01), the rest in one transaction.
func (s *Scheduler) applyIntake(ctx context.Context, run runRow, d draftRow, ev model.Event) error {
	out := ev.Intake
	text, problems := intakeFailureText(ev), []string{}
	doc := d.Doc
	if out != nil {
		text, problems = out.Reply, append(problems, out.Problems...)
		if out.Draft != nil {
			req := model.Requirement{ID: d.ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
				Spec: out.Draft.Spec, Branch: "foreman/" + d.ReqID, Hold: model.HoldNone, Status: model.StatusDraft, Size: out.Draft.Size}
			if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
				return err
			}
			doc = string(out.Raw)
		}
	} else {
		problems = d.Problems // a Run that left nothing says nothing new about the draft
	}
	raw, err := json.Marshal(problems)
	if err != nil {
		return err
	}
	offered := ""
	if out != nil && out.Submittable {
		offered = run.ID
	}
	return s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := addTurn(ctx, tx, d.ReqID, model.SpeakerIntake, text, s.now()); err != nil {
			return err
		}
		// A message that arrived since the Run began has cleared offered_run
		// already; only a reply to the newest message may offer [提交].
		_, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET doc = ?, problems = ?, answered = reading, applied_run = ?, touched_at = ?,
			offered_run = CASE WHEN ? <> '' AND NOT EXISTS (SELECT 1 FROM intake_turns t WHERE t.req_id = ? AND t.speaker = 'owner' AND t.seq > reading)
				THEN ? ELSE '' END
			WHERE req_id = ?`, doc, string(raw), run.ID, s.now(), offered, d.ReqID, offered, d.ReqID)
		return err
	})
}
