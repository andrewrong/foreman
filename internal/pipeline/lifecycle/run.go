package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// IntakeReply is what the owner is sent after an intake turn (D-098 ③). RunID
// is set when the draft passed every check: the reply then carries the
// [提交] and [继续修改] buttons, bound to that Run.
type IntakeReply struct {
	ReqID, Text, RunID string
}

// Replier delivers an intake reply to the owner. It is the owner channel
// (Telegram); nothing here learns which.
type Replier interface {
	Reply(ctx context.Context, r IntakeReply) error
}

// EnableReplies gives the channel intake replies go out on; the composition
// root calls it once the owner channel exists. Intake Runs start only
// afterwards, so a reply is never produced with nowhere to send it.
func (dr *Drafts) EnableReplies(r Replier) {
	dr.mu.Lock()
	defer dr.mu.Unlock()
	dr.reply = r
}

// Replier is the channel set by EnableReplies, nil before.
func (dr *Drafts) Replier() Replier {
	dr.mu.Lock()
	defer dr.mu.Unlock()
	return dr.reply
}

// IntakeRun is an intake Run that is pending or running, with its requirement.
type IntakeRun struct {
	ID, Model, ReqID string
}

// OpenRuns lists the pending or running intake Runs of the requirements
// serves accepts.
func (dr *Drafts) OpenRuns(ctx context.Context, serves func(reqID string) bool) ([]IntakeRun, error) {
	var runs []IntakeRun
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, `SELECT id, COALESCE(model, ''), req_id FROM runs
			WHERE role = 'intake' AND status IN ('pending', 'running') ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var r IntakeRun
			if err := rows.Scan(&r.ID, &r.Model, &r.ReqID); err != nil {
				return err
			}
			if serves(r.ReqID) {
				runs = append(runs, r)
			}
		}
		return rows.Err()
	})
	return runs, err
}

// StartRuns creates the pending Run of each draft with unanswered owner
// turns, for the requirements enabled accepts. reading records the newest turn
// the Run will read: it is what becomes answered when the Run's results are
// stored. modelOf picks the model of a turn from the draft's size (PI-3).
func (dr *Drafts) StartRuns(ctx context.Context, enabled func(reqID string) bool, modelOf func(model.Size) string) (bool, error) {
	type todo struct {
		reqID   string
		size    model.Size
		reading int
	}
	var list []todo
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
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
			if enabled(t.reqID) {
				list = append(list, t)
			}
		}
		return rows.Err()
	})
	for i, t := range list {
		if err != nil {
			return i > 0, err
		}
		err = dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
			_, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET reading = ? WHERE req_id = ?`, t.reading, t.reqID)
			return err
		})
		if err == nil {
			name := ""
			if modelOf != nil {
				name = modelOf(t.size)
			}
			_, err = dr.d.Engine.StartIntakeRun(ctx, dr.d.DB, t.reqID, name)
		}
	}
	return len(list) > 0, err
}

// Load reads the stored draft of a requirement.
func (dr *Drafts) Load(ctx context.Context, reqID string) (d Draft, err error) {
	err = dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		d, err = scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM intake_drafts d JOIN requirements r ON r.id = d.req_id WHERE d.req_id = ?`, reqID))
		return err
	})
	return d, err
}

// Discarded reports that the draft was cancelled or submitted, so a Run
// working on it has nothing left to do.
func (d Draft) Discarded() bool { return d.Cancelled || d.Status != string(model.StatusDraft) }

// Input gathers what the session of Run runID is told (PI-1): the draft and
// the conversation as the database has them.
func (dr *Drafts) Input(ctx context.Context, runID string, d Draft) (model.IntakeInput, error) {
	project, ok := dr.d.Resolve(d.ReqID)
	if !ok {
		project = model.ProjectOf(d.ReqID)
	}
	in := model.IntakeInput{RunID: runID, Constitution: dr.d.Constitution, Project: project, ReqID: d.ReqID,
		Draft: d.Doc, Problems: d.Problems}
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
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

// Finish stores what the Run left and sends the owner's reply; the caller ends
// the Run afterwards. Storing comes first and is skipped when it already
// happened for this Run (applied_run): a send that failed is retried on the
// next Tick by collecting again, and the owner may then see the reply twice,
// never lose it.
func (dr *Drafts) Finish(ctx context.Context, runID string, d Draft, ev model.Event, reply Replier) error {
	text, out := failureText(ev), ev.Intake
	if out != nil {
		text = out.Reply + refusal(out)
	}
	if d.AppliedRun != runID {
		if err := dr.apply(ctx, runID, d, ev); err != nil {
			return err
		}
	}
	r := IntakeReply{ReqID: d.ReqID, Text: text}
	if out != nil && out.Submittable {
		r.RunID = runID
	}
	if err := reply.Reply(ctx, r); err != nil {
		return fmt.Errorf("send reply: %w", err)
	}
	return nil
}

// refusal tells the owner why a draft the model called ready got no [提交]
// button, with the rule and the measured numbers of each problem. The same
// reasons reach the model in the next turn's context.
func refusal(out *model.IntakeOut) string {
	if out.Draft == nil || !out.Draft.Ready || out.Submittable || len(out.Problems) == 0 {
		return ""
	}
	return "\n\n草稿未通过检查，暂不能提交：\n- " + strings.Join(out.Problems, "\n- ")
}

// failureText is the reply when the session left nothing usable.
func failureText(ev model.Event) string {
	first, _, _ := strings.Cut(strings.TrimSpace(ev.Detail), "\n")
	return "I could not answer this time (" + first + "). Send your message again and I will retry."
}

// apply stores the draft, the reply turn and the verdict in one go: the draft
// goes through state (C-01), the rest in one transaction.
func (dr *Drafts) apply(ctx context.Context, runID string, d Draft, ev model.Event) error {
	out := ev.Intake
	text, problems := failureText(ev), []string{}
	doc := d.Doc
	if out != nil {
		text, problems = out.Reply, append(problems, out.Problems...)
		if out.Draft != nil {
			req := model.Requirement{ID: d.ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
				Spec: out.Draft.Spec, Branch: "foreman/" + d.ReqID, Hold: model.HoldNone, Status: model.StatusDraft, Size: out.Draft.Size}
			if err := state.InsertRequirement(ctx, dr.d.DB, req); err != nil {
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
		offered = runID
	}
	return dr.d.DB.Write(ctx, func(tx *sql.Tx) error {
		if err := addTurn(ctx, tx, d.ReqID, model.SpeakerIntake, text, dr.now()); err != nil {
			return err
		}
		// A message that arrived since the Run began has cleared offered_run
		// already; only a reply to the newest message may offer [提交].
		_, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET doc = ?, problems = ?, answered = reading, applied_run = ?, touched_at = ?,
			offered_run = CASE WHEN ? <> '' AND NOT EXISTS (SELECT 1 FROM intake_turns t WHERE t.req_id = ? AND t.speaker = 'owner' AND t.seq > reading)
				THEN ? ELSE '' END
			WHERE req_id = ?`, doc, string(raw), runID, dr.now(), offered, d.ReqID, offered, d.ReqID)
		return err
	})
}
