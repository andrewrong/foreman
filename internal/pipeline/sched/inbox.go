package sched

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// InboxMaxBytes is the largest draft the inbox reads (D-092); a bigger file is
// ignored and left where it is.
const InboxMaxBytes = 256 << 10

// InboxDir is the owner's submit directory (D-092): FOREMAN_HOME/inbox. The
// sandbox can neither read nor write it (the composition root lists it in the
// session policy's deny-write set, and the home as a whole is unreadable).
func InboxDir(home string) string { return filepath.Join(home, "inbox") }

// draftFile is draft.json (protocol-intake.yaml file).
type draftFile struct {
	SchemaVersion int        `json:"schema_version"`
	ReqID         string     `json:"req_id"`
	Spec          model.Spec `json:"spec"`
	Size          model.Size `json:"size"`
	SingleStep    *struct {
		Goal       string   `json:"goal"`
		Acceptance []string `json:"acceptance"`
		Touches    []string `json:"touches"`
	} `json:"single_step"`
	OpenQuestions []string `json:"open_questions"`
	Ready         bool     `json:"ready"`
}

// inbox processes every draft in the inbox once (D-092), at the start of each
// Tick: a valid draft
// becomes a submitted Requirement (size s: the build step and its integrate
// step, as the fast lane creates them; otherwise no steps and hold=replan
// through state-machine H01, the planner's job), and the file moves to inbox/done/; an invalid one moves
// to inbox/rejected/ with a same-name .err.txt listing every problem. It
// reports whether it handled any file. Symbolic links, non-regular files, dot
// files and files over InboxMaxBytes are ignored. Rows are written only
// through the state package (C-01).
func (s *Scheduler) inbox(ctx context.Context) (bool, error) {
	dir := InboxDir(s.d.Home)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inbox: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	handled := false
	var firstErr error
	for _, name := range names {
		path := filepath.Join(dir, name)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > InboxMaxBytes || strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := readLimited(path)
		if err != nil {
			continue
		}
		problems, req, steps := s.judgeDraft(ctx, raw)
		if len(problems) == 0 {
			if err := s.d.Engine.SubmitRequirement(ctx, s.d.DB, req, steps); err != nil {
				// A write failure is the daemon's, not the draft's: keep the file.
				if firstErr == nil {
					firstErr = fmt.Errorf("inbox: submit %s: %w", name, err)
				}
				continue
			}
			err = s.moveInbox(path, "done", "")
		} else {
			err = s.moveInbox(path, "rejected", strings.Join(problems, "\n")+"\n")
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("inbox: %s: %w", name, err)
		}
		handled = true
	}
	return handled, firstErr
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, InboxMaxBytes+1))
	if err == nil && len(raw) > InboxMaxBytes {
		err = errors.New("file grew past the limit")
	}
	return raw, err
}

// judgeDraft returns every problem of the draft; with none it also returns
// the Requirement and steps to store.
func (s *Scheduler) judgeDraft(ctx context.Context, raw []byte) ([]string, model.Requirement, []model.Step) {
	var d draftFile
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil {
		return []string{"draft.json: " + err.Error()}, model.Requirement{}, nil
	}
	if dec.More() {
		return []string{"draft.json: trailing data after the JSON object"}, model.Requirement{}, nil
	}
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if d.SchemaVersion != 1 {
		add("schema_version: %d is not supported (want 1)", d.SchemaVersion)
	}
	if !d.Ready {
		add("ready: must be true")
	}
	if len(d.OpenQuestions) > 0 {
		add("open_questions: must be empty, has %d", len(d.OpenQuestions))
	}
	if prefix := "R-" + s.d.Project + "-"; !strings.HasPrefix(d.ReqID, prefix) {
		add("req_id: %q must start with %q", d.ReqID, prefix)
	} else if used, err := s.reqIDUsed(ctx, d.ReqID); err != nil {
		add("req_id: cannot check whether %q is used: %v", d.ReqID, err)
	} else if used {
		add("req_id: %q is already used", d.ReqID)
	}
	req := model.Requirement{ID: d.ReqID, Kind: model.KindFeature, Source: model.SourceOwner, Priority: model.P2,
		SpecVersion: 1, Spec: d.Spec, Branch: "foreman/" + d.ReqID, Hold: model.HoldNone, Status: model.StatusSubmitted, Size: d.Size}
	for _, e := range validate.Requirement(req) {
		add("%s", e.Error())
	}
	var steps []model.Step
	if d.Size == model.SizeS {
		ss, ssProblems := singleSteps(d)
		problems = append(problems, ssProblems...)
		steps = ss
	}
	return problems, req, steps
}

// singleSteps is the fast lane (D-046): the one build step of single_step and
// the integrate step that follows it, as the M1 seed creates them.
func singleSteps(d draftFile) ([]model.Step, []string) {
	ss := d.SingleStep
	if ss == nil {
		return nil, []string{"single_step: required when size is s"}
	}
	var problems []string
	if strings.TrimSpace(ss.Goal) == "" {
		problems = append(problems, "single_step.goal: required")
	} else if n := len([]rune(ss.Goal)); n > 300 {
		problems = append(problems, fmt.Sprintf("single_step.goal: %d characters, at most 300 (E-STEP.goal)", n))
	}
	if len(ss.Acceptance) < 1 {
		problems = append(problems, "single_step.acceptance: needs at least 1 item (E-STEP.acceptance)")
	}
	ids := map[string]bool{}
	for _, o := range d.Spec.Outcome {
		ids[o.ID] = true
	}
	for _, id := range ss.Acceptance {
		if !ids[id] {
			problems = append(problems, fmt.Sprintf("single_step.acceptance: %q is not an id in spec.outcome", id))
		}
	}
	if len(ss.Touches) < 1 {
		problems = append(problems, "single_step.touches: needs at least 1 module")
	}
	if len(problems) > 0 {
		return nil, problems
	}
	return []model.Step{
		{ReqID: d.ReqID, Type: model.StepBuild, Goal: ss.Goal, Acceptance: ss.Acceptance, Touches: ss.Touches},
		{ReqID: d.ReqID, Type: model.StepIntegrate, Goal: "integrate " + d.ReqID, Acceptance: ss.Acceptance, Touches: ss.Touches,
			DependsOn: []string{d.ReqID + "/S1"}},
	}, nil
}

func (s *Scheduler) reqIDUsed(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requirements WHERE id = ?`, id).Scan(&n)
	})
	return n > 0, err
}

// moveInbox moves the file into inbox/<sub>/ (a name that is taken gets the
// clock's time appended) and, for a rejection, writes the reasons beside it
// first, so a crash in between never leaves a rejected file without them.
func (s *Scheduler) moveInbox(path, sub, reasons string) error {
	dest := filepath.Join(InboxDir(s.d.Home), sub)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	name := filepath.Base(path)
	target := filepath.Join(dest, name)
	if _, err := os.Lstat(target); err == nil {
		name = fmt.Sprintf("%s.%d", name, s.d.Clock.Now().UnixNano())
		target = filepath.Join(dest, name)
	}
	if reasons != "" {
		if err := os.WriteFile(target+".err.txt", []byte(reasons), 0o600); err != nil {
			return err
		}
	}
	return os.Rename(path, target)
}
