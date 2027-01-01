package failure

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// Actor is who must act on a stall (D-427).
type Actor string

const (
	// ActorMain: a foreman defect or a decision the main window may make.
	ActorMain Actor = "main"
	// ActorProject: project code or config; the project's requirement window.
	ActorProject Actor = "project"
	// ActorOwner: a real decision (drop, a spec trade-off, pushing main). The
	// ask pump already tells the owner of every open ask, so this is routed to
	// no one else and is not told again.
	ActorOwner Actor = "owner"
	// ActorDeployOwner: a merge waiting for a deploy only the owner may do (the
	// service's deploy is not "auto"). The owner is told once, the main window
	// never (D-433).
	ActorDeployOwner Actor = "deploy-owner"
	// ActorBlocked: requirements of an unserved project cannot start; the main
	// window, the project's window and the owner are all told (D-729).
	ActorBlocked Actor = "blocked"
)

// Stall is one thing that is stuck and needs somebody to act.
type Stall struct {
	// Key identifies the stall and its cause; a told stall is not told again
	// under the same key.
	Key      string
	Category string // ask, live, check
	Req      string // "" for a project-level stall
	Project  string
	Since    time.Time
	Actor    Actor
	Text     string // what is stuck, why, and what the actor does

	AskID     string // the open ask of an ask stall
	Signature string // the failure signature of the last repair round
	CIFailure bool   // handed off by a CI failure foreman did not cause
}

// Stalls routes every stall to the party that must act (D-427) without the
// owner relaying it: the main window gets a main note, a project's requirement
// window a mailbox note, and when that window is not running (or there is none)
// the owner gets a notice saying which window must act. Each stall is told once
// and reminded once after Remind.
type Stalls struct {
	Work, Global *sqlite.DB
	Clock        clock.Clock
	After        time.Duration // 0: routing is off
	Remind       time.Duration // 0: no reminder
	AutoRetry    bool
	Logf         func(string, ...any)

	// Main leaves a note for the main window.
	Main func(ctx context.Context, text string) error
	// Leave leaves a note in the mailbox of every requirement window of the
	// project and returns their ids.
	Leave func(project, text string) ([]string, error)
	// Running reports whether the window is running. An error means it cannot be
	// told; the window is then treated as not running.
	Running func(id string) (bool, error)
	// Wake pushes a running window to read its mailbox now (D-428); an error
	// means it was not reached. nil: windows are only left the note.
	Wake func(id string) error
	// Note leaves a mailbox note for the window id (the main window's, which has
	// no project); nil: the main note alone.
	Note func(id, text string) error
	// Owner sends the owner a notice.
	Owner func(ctx context.Context, text string) error
	// Retry answers the open ask of a requirement with its retry option.
	Retry func(ctx context.Context, req, askID string) error
	// Judge decides the mechanical cases; nil switches the automatic retry off.
	Judge Judge
	// ManualDeploy names the services of the project that a change of these files
	// deploys, when every one of them is deployed by hand (deploy is not "auto");
	// nil when any is automatic or there is none (D-433).
	ManualDeploy func(project string, files []string) []string
	// DeployFrom is the time before which a merge of these files is not expected
	// to run: the keeper defers an automatic deploy to the service's deploy
	// window, so it is the opening of the window the commit waits for, or the
	// latest opening while inside it. The zero time: no window involved (D-438).
	DeployFrom func(project string, files []string, now time.Time) time.Time
	// Unchecked lists the projects whose pre-work self-check is failed right now
	// and blocks dispatch, with the reason; an unchecked item blocks nothing and
	// is not listed (D-546).
	Unchecked func(ctx context.Context) map[string]string
	// Cause names what fails in a project Unchecked lists: a changed cause is
	// told again (D-729). nil or "": the project's stall alone.
	Cause func(project string) string
}

func (s Stalls) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf(f, a...)
	}
}

// Tick finds the stalls older than After, retries the mechanical ones and
// routes the rest.
func (s Stalls) Tick(ctx context.Context) {
	if s.After <= 0 {
		return
	}
	now := s.Clock.Now()
	stalls, err := s.scan(ctx, now)
	if err != nil {
		s.logf("stall scan: %v", err)
		return
	}
	for _, st := range stalls {
		if st.CIFailure && s.tryAuto(ctx, st) {
			continue
		}
		if now.Sub(st.Since) < s.After || st.Actor == ActorOwner {
			continue
		}
		prefix, due := s.due(ctx, st.Key, now)
		if !due || (prefix != "" && st.Actor == ActorDeployOwner) { // told once, no reminder
			continue
		}
		if err := s.deliver(ctx, st, prefix); err != nil {
			s.logf("stall %s: %v", st.Key, err) // not recorded: told again next tick
			continue
		}
		s.record(ctx, prefix, st.Key, now)
	}
}

const (
	toldKey   = "stall_told/"
	remindKey = "stall_remind/"
)

// due says whether the stall is to be told now: "" when it was never told, a
// reminder prefix when it was told Remind ago and not yet reminded.
func (s Stalls) due(ctx context.Context, key string, now time.Time) (string, bool) {
	told, reminded := s.meta(ctx, toldKey+key), s.meta(ctx, remindKey+key)
	switch {
	case told == "":
		return "", true
	case reminded == "" && s.Remind > 0:
		if at, err := time.Parse(time.RFC3339Nano, told); err == nil && now.Sub(at) >= s.Remind {
			return "【提醒，之前已告知】", true
		}
	}
	return "", false
}

func (s Stalls) record(ctx context.Context, prefix, key string, now time.Time) {
	k := toldKey + key
	if prefix != "" {
		k = remindKey + key
	}
	s.setMeta(ctx, k, now.UTC().Format(time.RFC3339Nano))
}

func (s Stalls) meta(ctx context.Context, key string) (v string) {
	_ = s.Global.Read(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
		if err == sql.ErrNoRows {
			return nil
		}
		return err
	})
	return v
}

func (s Stalls) setMeta(ctx context.Context, key, value string) {
	err := s.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
		return err
	})
	if err != nil {
		s.logf("stall meta %s: %v", key, err)
	}
}

func (s Stalls) delMeta(ctx context.Context, key string) {
	_ = s.Global.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `DELETE FROM meta WHERE key = ?`, key)
		return err
	})
}

// deliver sends the stall to its actor. The mailbox of a requirement window is
// read when the window starts, so a window that is not running, or that does
// not exist, gets an owner notice that names it and says to open it.
func (s Stalls) deliver(ctx context.Context, st Stall, prefix string) error {
	text := prefix + st.Text
	if st.Actor == ActorDeployOwner {
		return s.Owner(ctx, text)
	}
	if st.Actor == ActorBlocked {
		return s.deliverBlocked(ctx, st, text)
	}
	if st.Actor == ActorMain {
		if err := s.Main(ctx, text); err != nil {
			return err
		}
		s.pushMain(text)
		return nil
	}
	ids, err := s.Leave(st.Project, text)
	if err != nil {
		return err
	}
	if len(ids) == 0 {
		if err := s.Main(ctx, text); err != nil {
			return err
		}
		return s.Owner(ctx, fmt.Sprintf("项目 %s 没有需求窗口，%s 卡住了，无人接手。请执行 foreman window add 为它开一个需求窗口并启动它；留言已放进主窗口的备忘。\n%s", st.Project, orProject(st), st.Text))
	}
	var idle []string
	var unreached, unreachedIDs []string
	for _, id := range ids {
		if up, err := s.Running(id); err != nil || !up {
			idle = append(idle, id)
		} else if err := s.wake(id); err != nil {
			unreached, unreachedIDs = append(unreached, id+"（"+err.Error()+"）"), append(unreachedIDs, id)
		}
	}
	switch {
	case len(idle) == len(ids):
		return s.Owner(ctx, fmt.Sprintf("需求窗口 %s 没在运行，%s 卡住了，要它来处理。请执行 foreman window %s 启动它；留言已放在它的信箱，启动时会读到。\n%s", strings.Join(idle, "、"), orProject(st), idle[0], st.Text))
	case len(idle)+len(unreached) == len(ids):
		return s.Owner(ctx, fmt.Sprintf("需求窗口 %s 在运行但没能叫醒它，%s 卡住了，要它来处理。请执行 foreman window %s 切到它；留言已放在它的信箱，它下一次提示或调用工具时会读到。\n%s", strings.Join(unreached, "、"), orProject(st), unreachedIDs[0], st.Text))
	}
	return nil
}

func (s Stalls) wake(id string) error {
	if s.Wake == nil {
		return nil
	}
	return s.Wake(id)
}

// pushMain also pushes the note into the main window when it is running: the
// main note is shown at its start, a running one reads the mailbox. Failures
// only log, the main note is the record.
func (s Stalls) pushMain(text string) {
	if s.Note == nil {
		return
	}
	if up, err := s.Running("main"); err != nil || !up {
		return
	}
	if err := s.Note("main", text); err != nil {
		s.logf("stall note for main: %v", err)
		return
	}
	if err := s.wake("main"); err != nil {
		s.logf("stall wake main: %v", err)
	}
}

func orProject(st Stall) string {
	if st.Req != "" {
		return st.Req
	}
	return "项目 " + st.Project
}
