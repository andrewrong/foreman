package window

import (
	"fmt"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// How long the watcher waits for a new session to record itself (D-419).
const (
	reportPoll = time.Second
	reportWait = 2 * time.Minute
)

func (e Env) clk() clock.Clock {
	if e.Clock == nil {
		return clock.Real()
	}
	return e.Clock
}

// reportSession tells herdr which claude session runs in pane, so a client can
// bind the pane. The sandboxed session cannot reach herdr (D-373), so this runs
// in a foreman process outside it.
func reportSession(e Env, m machine, pane, session string) error {
	path, err := e.LookPath(m.Herdr)
	if err != nil {
		return err
	}
	return herdr{e, path}.call(nil, "pane", "report-agent-session", pane,
		"--source", "herdr:claude", "--agent", "claude", "--agent-session-id", session)
}

func warn(e Env, format string, args ...any) {
	fmt.Fprintf(e.Stderr, "foreman window: 警告："+format+"\n", args...)
}

// announceSession runs in `window _exec`, before the sandbox exec, with the
// unstripped environment (D-419). A resumed session is reported now; a new one
// does not exist yet, so a detached watcher outside the sandbox waits for it.
// Outside herdr there is no pane and nothing to do. Failures only warn.
func announceSession(e Env, m machine, w Window, session string) {
	pane := envValue(e.Environ, "HERDR_PANE_ID")
	if pane == "" {
		return
	}
	if session != "" {
		if err := reportSession(e, m, pane, session); err != nil {
			warn(e, "没能把会话 id 报给 herdr：%v", err)
		}
		return
	}
	if e.Start == nil {
		return
	}
	before, err := recordedSession(e.Home, w.ID)
	if err != nil {
		before = "-"
	}
	env := withEnv(e.Environ, map[string]string{"FOREMAN_HOME": e.Home}, func(string) bool { return false })
	if err := e.Start(m.Foreman, []string{m.Foreman, "window", "_report", w.ID, pane, before}, env, w.Cwd); err != nil {
		warn(e, "没能启动向 herdr 报告会话 id 的进程：%v", err)
	}
}

// watchSession is `window _report`: it waits until the SessionStart hook has
// recorded a session other than before, reports it to herdr and ends. It gives
// up after reportWait.
func watchSession(id, pane, before string, e Env) error {
	if !validID(id) || pane == "" || strings.HasPrefix(pane, "-") {
		return errUsage
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	clk := e.clk()
	deadline := clk.Now().Add(reportWait)
	for {
		if s, err := recordedSession(e.Home, id); err == nil && s != before {
			if err := reportSession(e, m, pane, s); err != nil {
				warn(e, "没能把 %s 的会话 id 报给 herdr：%v", id, err)
			}
			return nil
		}
		if !clk.Now().Before(deadline) {
			warn(e, "等不到 %s 记录会话 id，没有报给 herdr", id)
			return nil
		}
		<-clk.After(reportPoll)
	}
}
