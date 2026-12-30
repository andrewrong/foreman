// Package server is the daemon side of the Unix socket HTTP API (D-095). It
// also owns the Status snapshot type and the work.db queries behind it, so the
// client can build the same snapshot from a read-only database when the
// daemon is not running.
package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// HeartbeatStale is the age after which a heartbeat means the daemon is not
// running (D-095).
const HeartbeatStale = 3 * time.Minute

// Daemon states in Status.Daemon.
const (
	DaemonUp      = "up"      // answered, heartbeat fresh
	DaemonStalled = "stalled" // answered, heartbeat older than HeartbeatStale
	DaemonDown    = "down"    // did not answer
)

// timeLayout is the layout of the time columns (the writers use the same).
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

// Status is what `foreman status` shows. Times are absolute; ages are
// computed from Now when rendering.
type Status struct {
	Now          time.Time  `json:"now"`
	Daemon       string     `json:"daemon"`
	HeartbeatAt  time.Time  `json:"heartbeat_at"` // zero: no heartbeat file
	StartupKnown bool       `json:"startup_known"`
	Startup      []string   `json:"startup,omitempty"`
	Breaker      string     `json:"breaker,omitempty"`    // why the global circuit breaker is open (D-110 1); empty when closed
	Drain        *DrainInfo `json:"drain,omitempty"`      // set while keeper has the daemon draining for a deploy (D-140)
	Tools        string     `json:"tools,omitempty"`      // the one line of tool versions (D-537)
	Config       []string   `json:"config,omitempty"`     // revision in force, refused edit, restart-pending files (D-161)
	Health       []string   `json:"health,omitempty"`     // lines of unhealthy projects (D-104)
	Checkouts    []string   `json:"checkouts,omitempty"`  // project directories left behind and why (D-565)
	Caches       []string   `json:"caches,omitempty"`     // size of each project's warm cache (D-385)
	Privacy      []string   `json:"privacy,omitempty"`    // the daily privacy review (D-660)
	Gates        []string   `json:"gates,omitempty"`      // the last privacy gate run per project (D-692)
	Issues       []string   `json:"issues,omitempty"`     // open foreman issues (D-105 1)
	Onboarding   []string   `json:"onboarding,omitempty"` // failed or unconfirmed privacy onboarding items (D-127)
	Requirements []Req      `json:"requirements"`
	Sessions     []Session  `json:"sessions"`
	Waiting      []Wait     `json:"waiting"`
	Cost         Cost       `json:"cost"`
	Tokens       TokenUsage `json:"tokens"` // today's token use and its heaviest requirements (D-504)
	// Tier is the model tier line: mode, tier in effect and reason (D-651).
	Tier string `json:"tier,omitempty"`
	// QuotaPauseUntil is when the usage-limit pause of dispatch ends (D-173, D-504); nil when none runs.
	QuotaPauseUntil *time.Time  `json:"quota_pause_until,omitempty"`
	Rejections      []Rejection `json:"rejections,omitempty"`     // inbox drafts rejected in the last 24 hours, newest first (D-290)
	L0Waivers       int         `json:"l0_waivers,omitempty"`     // coder results that waived the L0 script in the last 24 hours (D-224)
	Resources       *Resources  `json:"resources,omitempty"`      // nil: the daemon is not serving it
	DBUnavailable   string      `json:"db_unavailable,omitempty"` // why the database could not be read
}

// Req is one active requirement.
type Req struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Priority string `json:"priority"`
	Phase    string `json:"phase"`
	Hold     string `json:"hold"`
	Step     string `json:"step,omitempty"` // current step id
	State    string `json:"state,omitempty"`
	Stage    string `json:"stage,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// WaitFor lists the prerequisite requirements not merged yet and Gone the
	// ones that were dropped or do not exist (D-173).
	WaitFor []string `json:"wait_for,omitempty"`
	Gone    []string `json:"gone,omitempty"`
	// WaitedBy lists the requirements still waiting for this one to merge.
	WaitedBy []string `json:"waited_by,omitempty"`
	// LastRun is the start of the requirement's latest Run. The schema keeps
	// no "entered this state at" time, so this is the closest honest "since".
	LastRun time.Time `json:"last_run"`
	// Note is what the latest ended Run said when it ended as bad_result: the
	// status value and the session's own text, already redacted and bounded.
	Note string `json:"note,omitempty"`
	// GateWait is why a merge Run still waits on the resource Gate, as
	// "code:resource" (D-358); empty when nothing waits.
	GateWait string `json:"gate_wait,omitempty"`
	// The facts below are read-only additions for the web Pipeline page (D-497).
	// BPReason is why a waiting blueprint requirement waits (deps, quota, infra,
	// access, base_red) and BPHold its hold kind; HandoffClass says who a
	// hand-off is for and Fault the foreman-caused event behind it.
	BPReason     string `json:"bp_reason,omitempty"`
	BPHold       string `json:"bp_hold,omitempty"`
	HandoffClass string `json:"handoff_class,omitempty"`
	Fault        string `json:"fault,omitempty"`
	// Stuck is the decide error the requirement fails with on every tick and
	// StuckCount how many ticks in a row (D-509).
	Stuck      string `json:"stuck,omitempty"`
	StuckCount int    `json:"stuck_count,omitempty"`
	// DroppedReason is why the owner or the pipeline dropped it.
	DroppedReason string `json:"dropped_reason,omitempty"`
	// CIQuotaSince is since when the CI quota wait of the project lasts (D-684).
	CIQuotaSince time.Time `json:"ci_quota_since,omitzero"`
	// NoteAt is when the run behind Note ended; LastEnded when the latest run
	// of the requirement ended (the zero time when none did).
	NoteAt    time.Time `json:"note_at"`
	LastEnded time.Time `json:"last_ended"`
	// PR is the requirement's pull request, nil when it has none.
	PR *PRRef `json:"pr,omitempty"`
	// Chain is where the requirement is in 提出 → 开发 → 合并 → 上线 (D-572):
	// one of the Chain* values, "" for a dropped or draft one. MergeSHA is the
	// merge commit once merged.
	Chain    string `json:"chain,omitempty"`
	MergeSHA string `json:"merge_sha,omitempty"`
	// LastRole and LastModels are the role and the model ids of the latest ended
	// Run, as its result reported them (D-586); empty for a Run recorded before
	// that, or without a result.
	LastRole   string   `json:"last_role,omitempty"`
	LastModels []string `json:"last_models,omitempty"`
}

// PRRef is a requirement's pull request. URL is built from the project's
// configured repository; the page only links to it and never calls GitHub.
type PRRef struct {
	Number int    `json:"number"`
	State  string `json:"state"`
	URL    string `json:"url,omitempty"`
}

// Session is a Run that has not ended.
type Session struct {
	RunID     string    `json:"run_id"`
	ReqID     string    `json:"req_id"`
	Role      string    `json:"role"`
	Model     string    `json:"model"`
	Status    string    `json:"status"`
	StartedAt time.Time `json:"started_at"`
	Pid       int       `json:"pid,omitempty"`
	PidStart  string    `json:"pid_start,omitempty"`
	Launching bool      `json:"launching,omitempty"` // pending, and its launch lock is held: the launch is in progress (D-149)
	Alive     bool      `json:"alive"`               // the process is there (ProbeSessions); never taken from the recorded status
}

// ProbeSessions fills Session.Alive: a Run recorded as running must have a
// live process, and status shows when it does not (D-148).
func (st *Status) ProbeSessions(alive func(pid int, start string) bool) {
	for i, s := range st.Sessions {
		st.Sessions[i].Alive = s.Pid > 0 && alive != nil && alive(s.Pid, s.PidStart)
	}
}

// Wait is something that needs the owner: an open ask or an owner/parked hold.
type Wait struct {
	Kind  string `json:"kind"` // ask | hold
	ReqID string `json:"req_id"`
	Ref   string `json:"ref"`  // ask id, or the hold name
	Text  string `json:"text"` // ask.what, or empty
	// The structured question (D-134); empty for asks made before it. Facts
	// and inferred are shown here only, never sent to Telegram.
	Category  string            `json:"category,omitempty"`
	Title     string            `json:"title,omitempty"`
	Situation string            `json:"situation,omitempty"`
	Options   []model.AskOption `json:"options,omitempty"`
	Facts     []model.AskFact   `json:"facts,omitempty"`
	Inferred  []string          `json:"inferred,omitempty"`
	Deadline  time.Time         `json:"deadline"`
	// Dev is true for a technical hold (H5, H7): it waits for the development
	// session, not the owner (D-110 2).
	Dev bool `json:"dev,omitempty"`
}

// Cost is the model cost (runs.usage cost_usd) of Runs started today and this
// week, in the local time zone given to Collect; the week starts on Monday.
type Cost struct {
	TodayUSD  float64 `json:"today_usd"`
	TodayRuns int     `json:"today_runs"`
	WeekUSD   float64 `json:"week_usd"`
	WeekRuns  int     `json:"week_runs"`
}

// HeartbeatFile is where the daemon writes its heartbeat (access.yaml layout).
func HeartbeatFile(home string) string { return filepath.Join(home, "heartbeat") }

// ReadHeartbeat returns the time of the last heartbeat under home; the zero
// time and no error when there is none.
func ReadHeartbeat(home string) (time.Time, error) {
	raw, err := os.ReadFile(HeartbeatFile(home))
	if os.IsNotExist(err) {
		return time.Time{}, nil
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
}

// Collect reads the work database into a Status (Daemon, HeartbeatAt and
// Startup are the caller's to fill). loc decides "today" and "this week".
func Collect(ctx context.Context, work *sqlite.DB, now time.Time, loc *time.Location) (Status, error) {
	st := Status{Now: now, Requirements: []Req{}, Sessions: []Session{}, Waiting: []Wait{}, Tokens: TokenUsage{Top: []TokenReq{}}}
	err := work.Read(ctx, func(tx *sql.Tx) error {
		var err error
		if st.Requirements, err = loadReqs(ctx, tx); err != nil {
			return err
		}
		if err = fillLastModels(ctx, tx, st.Requirements); err != nil {
			return err
		}
		if st.Sessions, err = loadSessions(ctx, tx); err != nil {
			return err
		}
		if st.Waiting, err = loadWaiting(ctx, tx, st.Requirements); err != nil {
			return err
		}
		st.Cost, err = loadCost(ctx, tx, now, loc)
		if err != nil {
			return err
		}
		if st.Tokens, err = loadTokens(ctx, tx, now, loc, st.Requirements); err != nil {
			return err
		}
		if st.Rejections, err = loadRejections(ctx, tx, now); err != nil {
			return err
		}
		// Best effort: a database older than the table has none to count.
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM l0_waivers WHERE at >= ?`, now.Add(-24*time.Hour).UTC().Format(timeLayout)).Scan(&st.L0Waivers)
		return nil
	})
	return st, err
}

// Rejection is an inbox draft that was rejected. Telegram is not told (D-290),
// so status is where the development session finds it.
type Rejection struct {
	At      time.Time `json:"at"`
	Subject string    `json:"subject"` // the draft's file name
	Message string    `json:"message"` // first line of the recorded notice
}

// loadRejections reads the intake_rejected notices of the last 24 hours from
// notify_queue, newest first, whether or not they were ever sent.
func loadRejections(ctx context.Context, tx *sql.Tx, now time.Time) ([]Rejection, error) {
	rows, err := tx.QueryContext(ctx, `SELECT subject, message, created_at FROM notify_queue
		WHERE kind = 'intake_rejected' AND created_at >= ? ORDER BY created_at DESC, id DESC`,
		now.Add(-24*time.Hour).UTC().Format(timeLayout))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rejection
	for rows.Next() {
		var r Rejection
		var msg, at string
		if err := rows.Scan(&r.Subject, &msg, &at); err != nil {
			return nil, err
		}
		r.Message, _, _ = strings.Cut(msg, "\n")
		r.At, _ = time.Parse(timeLayout, at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PhaseTracking is the phase shown for a requirement of a tracking-only
// project (D-124 ②): nothing is planned or built for it.
const PhaseTracking = "tracking"

// markTracking sets the tracking phase on the requirements of the named
// tracking-only projects.
func markTracking(st *Status, projects []string) {
	for i, r := range st.Requirements {
		if slices.Contains(projects, model.ProjectOf(r.ID)) {
			st.Requirements[i].Phase = PhaseTracking
		}
	}
}

func parseTime(s sql.NullString) time.Time {
	if !s.Valid {
		return time.Time{}
	}
	t, _ := time.Parse(timeLayout, s.String)
	return t
}

// reqScope picks which requirements loadReqs returns.
type reqScope int

const (
	scopeActive   reqScope = iota // the in-flight ones status lists
	scopeFinished                 // done, dropped or reporting ones, newest first
	scopeOne                      // exactly one id, whatever its phase
)

func loadReqs(ctx context.Context, tx *sql.Tx) ([]Req, error) {
	return loadReqsScope(ctx, tx, scopeActive, "")
}

// reqRow is one requirements row with what DerivedPhase needs.
type reqRow struct {
	req     Req
	in      validate.PhaseInput
	legacy  bool // D-262: a historic row of the removed flow
	trackOK bool // D-125: the tracked branch carries its Req trailer
}

func queryReqRows(ctx context.Context, tx *sql.Tx, only string) ([]reqRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT r.id, COALESCE(json_extract(r.spec, '$.title'), ''), r.priority,
		r.status, r.dropped_reason IS NOT NULL AND r.dropped_reason <> '', r.parked, r.hold,
		EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id),
		NOT EXISTS (SELECT 1 FROM pull_requests p WHERE p.req_id = r.id AND p.state <> 'merged'),
		EXISTS (SELECT 1 FROM runs u WHERE u.req_id = r.id AND u.role = 'planner' AND u.status IN ('pending', 'running')),
		(SELECT MAX(started_at) FROM runs u WHERE u.req_id = r.id),
		EXISTS (SELECT 1 FROM tracked_done t WHERE t.req_id = r.id),
		(SELECT CASE WHEN u.outcome = 'bad_result' THEN u.note END FROM runs u
			WHERE u.req_id = r.id AND u.status = 'ended' ORDER BY u.ended_at DESC, u.id DESC LIMIT 1),
		(SELECT substr(u.note, 7) FROM runs u WHERE u.req_id = r.id AND u.status IN ('pending', 'running')
			AND u.note LIKE 'gate: %' ORDER BY u.started_at DESC, u.id DESC LIMIT 1),
		CASE WHEN r.flow = 'blueprint' THEN COALESCE(json_extract(r.bp, '$.state'), 'drafted') END, r.flow = 'legacy',
		COALESCE(json_extract(r.bp, '$.reason'), ''), COALESCE(json_extract(r.bp, '$.hold'), ''),
		COALESCE(json_extract(r.bp, '$.handoff_class'), ''), COALESCE(json_extract(r.bp, '$.fault'), ''),
		COALESCE(json_extract(r.bp, '$.stuck.error'), ''), COALESCE(json_extract(r.bp, '$.stuck.count'), 0),
		COALESCE(r.dropped_reason, ''),
		(SELECT CASE WHEN u.outcome = 'bad_result' THEN u.ended_at END FROM runs u
			WHERE u.req_id = r.id AND u.status = 'ended' ORDER BY u.ended_at DESC, u.id DESC LIMIT 1),
		(SELECT MAX(ended_at) FROM runs u WHERE u.req_id = r.id),
		(SELECT p.number FROM pull_requests p WHERE p.req_id = r.id), COALESCE((SELECT p.state FROM pull_requests p WHERE p.req_id = r.id), '')
		FROM requirements r WHERE (? = '' OR r.id = ?) ORDER BY r.id`, only, only)
	if err != nil {
		return nil, err
	}
	var all []reqRow
	for rows.Next() {
		var x reqRow
		var status, hold string
		var parked bool
		var last, note, gateWait, bp, noteAt, ended sql.NullString
		var prNum sql.NullInt64
		var prState string
		if err := rows.Scan(&x.req.ID, &x.req.Title, &x.req.Priority, &status, &x.in.HasDroppedReason, &parked, &hold,
			&x.in.HasPR, &x.in.AllPRsMerged, &x.in.PlannerRunActive, &last, &x.trackOK, &note, &gateWait, &bp, &x.legacy,
			&x.req.BPReason, &x.req.BPHold, &x.req.HandoffClass, &x.req.Fault, &x.req.Stuck, &x.req.StuckCount, &x.req.DroppedReason, &noteAt, &ended, &prNum, &prState); err != nil {
			_ = rows.Close()
			return nil, err
		}
		x.in.Status, x.in.Parked, x.in.Hold = model.ReqStatus(status), parked, model.Hold(hold)
		x.in.BPState = bp.String
		x.req.Hold, x.req.LastRun, x.req.Note = hold, parseTime(last), note.String
		x.req.GateWait = gateWait.String
		x.req.NoteAt, x.req.LastEnded = parseTime(noteAt), parseTime(ended)
		if prNum.Valid {
			x.req.PR = &PRRef{Number: int(prNum.Int64), State: prState}
		}
		all = append(all, x)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return all, nil
}

// inScope reports whether a requirement in phase ph belongs to the scope.
func inScope(scope reqScope, ph model.Phase) bool {
	switch scope {
	case scopeOne:
		return true
	case scopeFinished:
		return ph == model.PhaseDone || ph == model.PhaseDropped || ph == model.PhaseReporting
	}
	return ph != model.PhaseDone && ph != model.PhaseDropped && ph != model.PhaseDraft && ph != model.PhaseReporting
}

// addPrereqs fills WaitFor and Gone from the requirement's prerequisites and
// records it as a waiter of each unsatisfied one.
func addPrereqs(ctx context.Context, tx *sql.Tx, req *Req, waiters map[string][]string) error {
	ps, err := bpapply.PrereqStates(ctx, tx, req.ID)
	if err != nil {
		return err
	}
	for _, p := range ps {
		switch {
		case p.Gone():
			req.Gone = append(req.Gone, p.ID)
		case !p.Satisfied():
			req.WaitFor = append(req.WaitFor, p.ID)
			waiters[p.ID] = append(waiters[p.ID], req.ID)
		}
	}
	return nil
}

func loadReqsScope(ctx context.Context, tx *sql.Tx, scope reqScope, only string) ([]Req, error) {
	all, err := queryReqRows(ctx, tx, only)
	if err != nil {
		return nil, err
	}
	out := []Req{}
	waiters := map[string][]string{} // prerequisite -> active requirements still waiting for its merge
	for _, x := range all {
		if x.trackOK && x.in.Status == model.StatusSubmitted && !x.in.HasDroppedReason {
			if scope == scopeActive {
				continue // done by trailer (D-125): phase done, not an active requirement
			}
			x.req.Phase = string(model.PhaseDone)
			out = append(out, x.req)
			continue
		}
		var steps []model.Step
		if !x.legacy { // D-262: a legacy row is shown as archived, its steps are not expanded
			var err error
			if steps, err = loadSteps(ctx, tx, x.req.ID); err != nil {
				return nil, err
			}
		}
		x.in.HasSteps, x.in.NonTerminalIntegrate, x.in.NonTerminalWork = validate.StepFlags(steps)
		// No feedback-report table exists yet, so ReportGenerated stays false:
		// a merged requirement reads "reporting" and is not listed as active.
		x.req.Phase = string(validate.DerivedPhase(x.in))
		if !inScope(scope, model.Phase(x.req.Phase)) {
			continue
		}
		if x.legacy {
			x.req.Phase = "legacy (archived)"
		}
		if cur := currentStep(steps); cur != nil {
			x.req.Step, x.req.State, x.req.Stage, x.req.Reason = cur.ID, string(cur.State), string(cur.Stage), cur.Reason
		}
		if x.req.BPReason == "ci_quota" { // D-684
			if x.req.CIQuotaSince, err = bpapply.QuotaWaitSince(ctx, tx, x.req.ID); err != nil {
				return nil, err
			}
		}
		if err := addPrereqs(ctx, tx, &x.req, waiters); err != nil {
			return nil, err
		}
		out = append(out, x.req)
	}
	for i := range out {
		out[i].WaitedBy = waiters[out[i].ID]
	}
	if err := fillChain(ctx, tx, out); err != nil {
		return nil, err
	}
	return out, nil
}

func loadSteps(ctx context.Context, tx *sql.Tx, reqID string) ([]model.Step, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, type, state, stage, COALESCE(reason, '') FROM steps WHERE req_id = ? ORDER BY seq`, reqID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var steps []model.Step
	for rows.Next() {
		var s model.Step
		var typ, st, stage string
		if err := rows.Scan(&s.ID, &typ, &st, &stage, &s.Reason); err != nil {
			return nil, err
		}
		s.Type, s.State, s.Stage = model.StepType(typ), model.StepState(st), model.Stage(stage)
		steps = append(steps, s)
	}
	return steps, rows.Err()
}

// currentStep is the running step if any, else the first non-terminal one.
func currentStep(steps []model.Step) *model.Step {
	var first *model.Step
	for i := range steps {
		s := &steps[i]
		if s.State == model.StateDone || s.State == model.StateDropped {
			continue
		}
		if s.State == model.StateRunning {
			return s
		}
		if first == nil {
			first = s
		}
	}
	return first
}

func loadSessions(ctx context.Context, tx *sql.Tx) ([]Session, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, req_id, role, COALESCE(model, ''), status, started_at, COALESCE(pid, 0), COALESCE(pid_start, '')
		FROM runs WHERE status IN ('pending', 'running', 'killing') ORDER BY started_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		var s Session
		var at string
		if err := rows.Scan(&s.RunID, &s.ReqID, &s.Role, &s.Model, &s.Status, &at, &s.Pid, &s.PidStart); err != nil {
			return nil, err
		}
		s.StartedAt = parseTime(sql.NullString{String: at, Valid: true})
		out = append(out, s)
	}
	return out, rows.Err()
}

func loadWaiting(ctx context.Context, tx *sql.Tx, reqs []Req) ([]Wait, error) {
	out := []Wait{}
	devReqs := map[string]bool{} // requirements whose open ask is a technical hold
	rows, err := tx.QueryContext(ctx, `SELECT id, req_id, h_item, what, deadline, COALESCE(category, ''), COALESCE(content, ''), options FROM asks WHERE status = 'open' ORDER BY sent_at, id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var w Wait
		var h, dl, content, opts string
		if err := rows.Scan(&w.Ref, &w.ReqID, &h, &w.Text, &dl, &w.Category, &content, &opts); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if content != "" {
			var c struct {
				Title, Situation string
				Facts            []model.AskFact
				Inferred         []string
			}
			if err := json.Unmarshal([]byte(content), &c); err == nil {
				w.Title, w.Situation, w.Facts, w.Inferred = c.Title, c.Situation, c.Facts, c.Inferred
				_ = json.Unmarshal([]byte(opts), &w.Options)
			}
		}
		w.Kind, w.Ref, w.Dev = "ask", w.Ref+" "+h, model.DevHold(h)
		if w.Dev {
			devReqs[w.ReqID] = true
		}
		w.Deadline = parseTime(sql.NullString{String: dl, Valid: true})
		out = append(out, w)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for _, r := range reqs {
		if r.Hold != string(model.HoldOwner) && r.Hold != string(model.HoldParked) {
			continue
		}
		var dl sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT hold_deadline FROM requirements WHERE id = ?`, r.ID).Scan(&dl)
		if err != nil {
			return nil, err
		}
		out = append(out, Wait{Kind: "hold", ReqID: r.ID, Ref: r.Hold, Deadline: parseTime(dl), Dev: devReqs[r.ID]})
	}
	return out, nil
}

// weekStart is Monday 00:00 of now's week in loc.
func weekStart(now time.Time, loc *time.Location) time.Time {
	n := now.In(loc)
	day := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	back := (int(day.Weekday()) + 6) % 7
	return day.AddDate(0, 0, -back)
}

func loadCost(ctx context.Context, tx *sql.Tx, now time.Time, loc *time.Location) (Cost, error) {
	n := now.In(loc)
	today := time.Date(n.Year(), n.Month(), n.Day(), 0, 0, 0, 0, loc)
	week := weekStart(now, loc)
	rows, err := tx.QueryContext(ctx, `SELECT started_at, COALESCE(json_extract(usage, '$.cost_usd'), 0)
		FROM runs WHERE usage IS NOT NULL AND started_at >= ?`, week.UTC().Format(timeLayout))
	if err != nil {
		return Cost{}, err
	}
	defer rows.Close()
	var c Cost
	for rows.Next() {
		var at string
		var usd float64
		if err := rows.Scan(&at, &usd); err != nil {
			return Cost{}, err
		}
		t := parseTime(sql.NullString{String: at, Valid: true})
		if t.Before(week) {
			continue
		}
		c.WeekUSD, c.WeekRuns = c.WeekUSD+usd, c.WeekRuns+1
		if !t.Before(today) {
			c.TodayUSD, c.TodayRuns = c.TodayUSD+usd, c.TodayRuns+1
		}
	}
	return c, rows.Err()
}
