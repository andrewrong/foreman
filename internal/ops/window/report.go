package window

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// How often the follower looks at the session file (D-517).
const reportPoll = time.Second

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
// unstripped environment (D-419, D-517). A resumed session is reported now. Then
// a detached follower outside the sandbox reports every later change of the
// recorded id, for as long as this process (the window, through the exec chain)
// lives. Outside herdr there is no pane and nothing to do. Failures only warn.
func announceSession(e Env, m machine, w Window, session string) {
	pane := envValue(e.Environ, "HERDR_PANE_ID")
	if pane == "" {
		return
	}
	last := "-"
	if session != "" {
		last = session
		if err := reportSession(e, m, pane, session); err != nil {
			warn(e, "没能把会话 id 报给 herdr：%v", err)
		}
	} else if before, err := recordedSession(e.Home, w.ID); err == nil {
		last = before
	}
	if e.Start == nil {
		return
	}
	env := withEnv(e.Environ, map[string]string{"FOREMAN_HOME": e.Home}, func(string) bool { return false })
	argv := []string{m.Foreman, "window", "_report", w.ID, pane, last, strconv.Itoa(e.Pid)}
	if err := e.Start(m.Foreman, argv, env, w.Cwd); err != nil {
		warn(e, "没能启动向 herdr 报告会话 id 的进程：%v", err)
	}
}

// followSession is `window _report`: until the window's process pid is gone it
// polls the recorded session id (the SessionStart hook rewrites it on start,
// /clear and resume) and reports each id other than the last one it handled.
// A failed report is a warning; the next change is reported as usual.
func followSession(id, pane, last, pid string, e Env) error {
	n, err := strconv.Atoi(pid)
	if !validID(id) || pane == "" || strings.HasPrefix(pane, "-") || err != nil || n <= 0 || e.Alive == nil {
		return errUsage
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	clk := e.clk()
	for e.Alive(n) {
		if s, err := recordedSession(e.Home, id); err == nil && s != last {
			last = s
			if err := reportSession(e, m, pane, s); err != nil {
				warn(e, "没能把 %s 的会话 id 报给 herdr：%v", id, err)
			}
		}
		<-clk.After(reportPoll)
	}
	return nil
}
