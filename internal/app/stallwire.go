package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/app/failure"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/pipeline/state"
	"github.com/andrewrong/foreman/internal/report/livetrack"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// kindStallOwner is the notify_queue kind of the owner notice that says which
// window must act on a stall (D-427).
const kindStallOwner = "outcome_stall"

// stallWindowEnv is how the daemon reads a window's state: the same claude
// listing the window command uses. The listing runs outside the sandbox, with
// a bound on a hung claude (real-clock: bounds an external command).
func stallWindowEnv(home string, logf func(string, ...any)) window.Env {
	user, _ := os.UserHomeDir()
	return window.Env{Home: home, UserHome: user, Environ: []string{"FOREMAN_CALLER=foreman"}, Logf: logf, LookPath: exec.LookPath,
		Output: func(name string, args ...string) ([]byte, error) {
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second) // real-clock: bounds an external command
			defer cancel()
			return exec.CommandContext(ctx, name, args...).Output()
		}}
}

// TickStalls routes the stalls of the daemon to the window that must act (D-427).
func (a *App) TickStalls(ctx context.Context, cfg Config) {
	if a.Stores == nil {
		return
	}
	a.stalls(cfg).Tick(ctx)
	// D-454: a hand-off no window settled in time becomes an owner line.
	if _, err := state.EscalateHandoffs(ctx, a.Stores.Work, cfg.Clock.Now(), cfg.Notify.HandoffEscalateAfter.D()); err != nil && cfg.Logf != nil {
		cfg.Logf("handoff escalation: %v", err)
	}
}

func (a *App) stalls(cfg Config) failure.Stalls {
	env := stallWindowEnv(cfg.Home, cfg.Logf)
	return failure.Stalls{
		Work: a.Stores.Work, Global: a.Stores.Global, Clock: cfg.Clock, Logf: cfg.Logf,
		After: cfg.Notify.StallAfter.D(), Remind: cfg.Notify.StallRemindAfter.D(), AutoRetry: cfg.Notify.StallAutoRetry,
		Main:    func(ctx context.Context, text string) error { return a.addMainNote(ctx, cfg.Clock, text) },
		Leave:   func(project, text string) ([]string, error) { return window.LeaveForProject(env, project, text) },
		Running: func(id string) (bool, error) { return window.Running(env, id) },
		Wake:    func(id string) error { return window.Wake(env, id) },
		Note:    func(id, text string) error { return window.LeaveNote(env, id, text) },
		Owner: func(ctx context.Context, text string) error {
			now := cfg.Clock.Now().UTC().Format("2006-01-02T15:04:05Z")
			return a.Stores.Work.Write(ctx, func(tx *sql.Tx) error {
				_, err := tx.ExecContext(ctx, `INSERT INTO notify_queue (kind, req_id, subject, message, created_at) VALUES (?, NULL, ?, ?, ?)`,
					kindStallOwner, "stall@"+now, text, now)
				return err
			})
		},
		Retry: func(ctx context.Context, req, askID string) error {
			return a.Sched.Drafts().Blueprint().OwnerAnswer(ctx, req, askID, "retry")
		},
		Judge:        stallJudge{a},
		Unchecked:    a.uncheckedProjects,
		ManualDeploy: a.manualDeployServices,
		DeployFrom:   a.deployWindowStart,
	}
}

// manualDeployServices names the services a change of files deploys in the
// project when every one of them is deployed by hand (deploy is not "auto"),
// which only the owner may do; nil when any is automatic, there is none, or
// services.toml cannot be read (D-433).
func (a *App) manualDeployServices(project string, files []string) []string {
	if a.live == nil {
		return nil
	}
	need := a.neededServices(livetrack.Pending{Req: livetrack.Req{Project: project}, Files: files})
	names := make([]string, 0, len(need))
	for _, s := range need {
		if s.Deploy == "auto" {
			return nil
		}
		names = append(names, s.Name)
	}
	return names
}

// deployWindowStart is the latest time the keeper's deploy window of any
// automatic service a change of files deploys opened (or opens next, while it
// is closed); the zero time when none has a window (D-438). Manual services are
// not deferred by the keeper.
func (a *App) deployWindowStart(project string, files []string, now time.Time) time.Time {
	if a.live == nil {
		return time.Time{}
	}
	var from time.Time
	for _, s := range a.neededServices(livetrack.Pending{Req: livetrack.Req{Project: project}, Files: files}) {
		if s.Deploy != "auto" {
			continue
		}
		if w, ok := s.WindowStart(now); ok && w.After(from) {
			from = w
		}
	}
	return from
}

// uncheckedProjects names the projects whose pre-work self-check did not
// pass: the ones the daemon skipped at startup, and the ones whose latest
// check has an item failed or unchecked now (S2 unknown, S4; D-428).
func (a *App) uncheckedProjects(context.Context) map[string]string {
	bad := map[string]string{}
	if a.Onboard != nil {
		for p, d := range a.Onboard.Unsettled() {
			bad[p] = d
		}
	}
	for _, c := range a.Startup {
		if name, ok := strings.CutPrefix(c.Name, "project-"); ok && !c.OK {
			bad[name] = c.Detail
		}
	}
	return bad
}

// stallJudge reads the mirror of the requirement's project to decide the
// mechanical retry: its failing tests against what the diff changed, and
// whether the default branch moved past the branch.
type stallJudge struct{ a *App }

func (j stallJudge) handoff(ctx context.Context, req string) (m *session.Mirror, head string, err error) {
	err = j.a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COALESCE(json_extract(bp, '$.handoff_head'), '') FROM requirements WHERE id = ?`, req).Scan(&head)
	})
	if err != nil {
		return nil, "", err
	}
	if m = j.a.projectMirror(model.ProjectOf(req)); m == nil || head == "" {
		return nil, "", sql.ErrNoRows
	}
	return m, head, nil
}

func (j stallJudge) Unrelated(ctx context.Context, req string) (bool, error) {
	m, head, err := j.handoff(ctx, req)
	if err != nil {
		return false, err
	}
	var failing []string
	err = j.a.Stores.Work.Read(ctx, func(tx *sql.Tx) error {
		rs, err := tx.QueryContext(ctx, `SELECT failing_tests FROM findings WHERE req_id = ? AND kind = 'check' AND status = 'open'`, req)
		if err != nil {
			return err
		}
		defer rs.Close()
		for rs.Next() {
			var raw string
			var one []string
			if err := rs.Scan(&raw); err != nil {
				return err
			}
			if json.Unmarshal([]byte(raw), &one) == nil {
				failing = append(failing, one...)
			}
		}
		return rs.Err()
	})
	if err != nil {
		return false, err
	}
	base, err := m.DefaultHead(ctx)
	if err != nil {
		return false, err
	}
	changed, err := m.ChangedFiles(ctx, base, head)
	if err != nil {
		return false, err
	}
	return failure.Untouched(failing, changed), nil
}

func (j stallJudge) MainAdvanced(ctx context.Context, req string) (bool, error) {
	m, head, err := j.handoff(ctx, req)
	if err != nil {
		return false, err
	}
	base, err := m.DefaultHead(ctx)
	if err != nil {
		return false, err
	}
	has, err := m.Contains(ctx, base, head)
	return !has, err
}
