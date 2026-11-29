package sched

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// The owner-facing side of intake (D-098): the calls the Telegram handler
// makes through the composition root. Drafts are requirements rows with
// status draft, so creating and saving one goes through state (C-01); the
// conversation is intake_turns and the rest of a draft is intake_drafts.

// ErrNoDraft means the owner wrote with no draft in progress.
var ErrNoDraft = errors.New("sched: no draft in progress")

// ErrUnknownProject means /new named a project this daemon does not serve.
var ErrUnknownProject = errors.New("unknown project")

// ErrProjectRequired means /new named no project while several are served.
var ErrProjectRequired = errors.New("the project is required")

// ErrStale means a [提交] tap no longer matches the draft: the owner wrote
// again, a turn is still being answered, or the draft was cancelled or
// submitted meanwhile.
var ErrStale = errors.New("sched: the draft changed since this button was shown")

// MaxIntakeText is the longest owner message kept (Telegram's own limit).
const MaxIntakeText = 4096

// draftRow is the stored side of a draft.
type draftRow struct {
	ReqID, Doc, AppliedRun, OfferedRun string
	Problems                           []string
	Answered, Reading                  int
	Cancelled                          bool
	Status                             string
	Size                               model.Size
}

const draftCols = `d.req_id, d.doc, d.problems, d.answered, d.reading, d.applied_run, d.offered_run, d.cancelled, r.status, r.size`

func scanDraft(sc interface{ Scan(...any) error }) (draftRow, error) {
	var d draftRow
	var problems string
	var cancelled int
	if err := sc.Scan(&d.ReqID, &d.Doc, &problems, &d.Answered, &d.Reading, &d.AppliedRun, &d.OfferedRun, &cancelled, &d.Status, &d.Size); err != nil {
		return d, err
	}
	d.Cancelled = cancelled == 1
	return d, json.Unmarshal([]byte(problems), &d.Problems)
}

// activeDraft is the most recently touched draft that is neither cancelled
// nor submitted (D-098 ①: plain text goes to the most recently active draft).
func activeDraft(ctx context.Context, tx *sql.Tx) (draftRow, error) {
	d, err := scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM intake_drafts d JOIN requirements r ON r.id = d.req_id
		WHERE d.cancelled = 0 AND r.status = 'draft' ORDER BY d.touched_at DESC, d.req_id DESC LIMIT 1`))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNoDraft
	}
	return d, err
}

func (s *Scheduler) now() string { return s.d.Clock.Now().UTC().Format(timeLayout) }

// IntakeNew opens a new draft (D-098 ① "/new"). project may be empty only
// while this daemon serves one project (D-100: with several, the name is
// required, ErrProjectRequired); naming one it does not serve is
// ErrUnknownProject. The new draft becomes the most recently active one.
func (s *Scheduler) IntakeNew(ctx context.Context, project string) (string, error) {
	names := strings.Join(s.Projects(), ", ")
	switch {
	case project == "" && len(s.projects) == 1:
		project = s.order[0]
	case project == "":
		return "", fmt.Errorf("%w (projects: %s)", ErrProjectRequired, names)
	case s.projects[project] == nil:
		return "", fmt.Errorf("%w %q (projects: %s)", ErrUnknownProject, project, names)
	}
	var n int
	prefix := "R-" + project + "-"
	// The number is the digits after the prefix: "R-foo-1-3" belongs to
	// project foo-1, not to foo.
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(CAST(substr(id, ?) AS INTEGER)), 0) + 1 FROM requirements
			WHERE substr(id, 1, ?) = ? AND substr(id, ?) NOT GLOB '*[^0-9]*' AND length(id) > ?`,
			len(prefix)+1, len(prefix), prefix, len(prefix)+1, len(prefix)).Scan(&n)
	})
	if err != nil {
		return "", err
	}
	id := fmt.Sprintf("%s%d", prefix, n)
	req := model.Requirement{ID: id, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2, SpecVersion: 1,
		Branch: "foreman/" + id, Hold: model.HoldNone, Status: model.StatusDraft, Size: model.SizeS}
	if err := state.InsertRequirement(ctx, s.d.DB, req); err != nil {
		return "", err
	}
	err = s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO intake_drafts (req_id, touched_at) VALUES (?, ?)`, id, s.now())
		return err
	})
	return id, err
}

// IntakeMessage records an owner message as a turn of the most recently active
// draft (PI-2: the speaker comes from where the message arrived, never from
// its text) and clears that draft's live [提交] button. The next Tick starts
// the intake Run; messages that arrive while one runs are merged into the
// following turn (D-098 ④).
func (s *Scheduler) IntakeMessage(ctx context.Context, text string) (string, error) {
	if text = strings.TrimSpace(text); len([]rune(text)) > MaxIntakeText {
		text = string([]rune(text)[:MaxIntakeText])
	}
	var id string
	err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		d, err := activeDraft(ctx, tx)
		if err != nil {
			return err
		}
		id = d.ReqID
		if err := addTurn(ctx, tx, id, model.SpeakerOwner, text, s.now()); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE intake_drafts SET offered_run = '', touched_at = ? WHERE req_id = ?`, s.now(), id)
		return err
	})
	return id, err
}

// addTurn appends a turn with the next seq of the draft.
func addTurn(ctx context.Context, tx *sql.Tx, reqID, speaker, text, at string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO intake_turns (req_id, seq, speaker, text, at)
		SELECT ?, COALESCE(MAX(seq), 0) + 1, ?, ?, ? FROM intake_turns WHERE req_id = ?`, reqID, speaker, text, at, reqID)
	return err
}

// IntakeCancel discards the most recently active draft (D-098 ① "/cancel"):
// its pending intake Run is dropped, a running one is discarded when it ends.
func (s *Scheduler) IntakeCancel(ctx context.Context) (string, error) {
	var id string
	err := s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		d, err := activeDraft(ctx, tx)
		if err != nil {
			return err
		}
		id = d.ReqID
		if _, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET cancelled = 1, offered_run = '' WHERE req_id = ?`, id); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE runs SET status = 'killed' WHERE role = 'intake' AND req_id = ? AND status = 'pending'`, id)
		return err
	})
	return id, err
}

// IntakeSubmit is the owner's tap on [提交] under the reply of intake Run
// runID. A tap that no longer matches the draft is ErrStale. The draft is
// validated again, and a failure comes back as problems with nothing changed;
// otherwise the draft is submitted through the same state path as the inbox
// (D-092): size s gets its single step, anything else goes to the planner.
func (s *Scheduler) IntakeSubmit(ctx context.Context, runID string) (problems []string, err error) {
	var d draftRow
	err = s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		var live, unanswered int
		var reqID string
		if err := tx.QueryRowContext(ctx, `SELECT req_id FROM runs WHERE id = ? AND role = 'intake'`, runID).Scan(&reqID); err != nil {
			return ErrStale
		}
		var err error
		if d, err = scanDraft(tx.QueryRowContext(ctx, `SELECT `+draftCols+` FROM intake_drafts d JOIN requirements r ON r.id = d.req_id WHERE d.req_id = ?`, reqID)); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM runs WHERE req_id = ? AND role = 'intake' AND status IN ('pending', 'running', 'killing')`, reqID).Scan(&live); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM intake_turns WHERE req_id = ? AND speaker = 'owner' AND seq > ?`, reqID, d.Answered).Scan(&unanswered); err != nil {
			return err
		}
		if d.Cancelled || d.Status != string(model.StatusDraft) || d.OfferedRun != runID || live > 0 || unanswered > 0 {
			return ErrStale
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	draft, err := validate.DecodeDraft([]byte(d.Doc))
	if err != nil {
		return []string{err.Error()}, nil
	}
	problems, req, steps := validate.Draft(draft)
	if draft.ReqID != d.ReqID {
		problems = append(problems, fmt.Sprintf("req_id: %q must be %q", draft.ReqID, d.ReqID))
	}
	if len(problems) > 0 {
		return problems, nil
	}
	if err := s.d.Engine.SubmitRequirement(ctx, s.d.DB, req, steps); err != nil {
		return nil, err
	}
	return nil, s.d.DB.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE intake_drafts SET offered_run = '' WHERE req_id = ?`, d.ReqID)
		return err
	})
}
