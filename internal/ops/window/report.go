package window

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/natefinch/lumberjack.v2"

	"github.com/andrewrong/foreman/internal/clock"
)

const (
	// How often the follower looks at the session file (D-517), and so how soon
	// a failed report is sent again (D-688).
	reportPoll = time.Second
	// How soon a report herdr accepted but did not keep is sent again (D-688).
	mismatchRetry = 30 * time.Second
	// The least time between two warnings about the same session id (D-688).
	reportLogEvery = time.Minute

	reportLogFile = "herdr.log" // in the window's directory, one old file kept
	reportLogMB   = 1
	reportSeqFile = "herdr-seq" // the last --seq sent for the window
)

func (e Env) clk() clock.Clock {
	if e.Clock == nil {
		return clock.Real()
	}
	return e.Clock
}

func warn(e Env, format string, args ...any) {
	fmt.Fprintf(e.Stderr, "foreman window: 警告："+format+"\n", args...)
}

// reporter tells herdr which claude session runs in pane, so a client can bind
// the pane. The sandboxed session cannot reach herdr (D-373), so this runs in a
// foreman process outside it, and writes where that window may not (D-372).
type reporter struct {
	e            Env
	m            machine
	window, pane string

	log      *lumberjack.Logger
	warned   string // the session id of the last warning
	warnedAt time.Time
}

func newReporter(e Env, m machine, window, pane string) *reporter {
	return &reporter{e: e, m: m, window: window, pane: pane, log: &lumberjack.Logger{
		Filename: filepath.Join(windowDir(e.Home, window), reportLogFile), MaxSize: reportLogMB, MaxBackups: 1}}
}

// problem warns on stderr (the owner's Chinese) and in the log file, which is
// all a detached follower has. Ids and command errors only, at most one warning
// per session id in reportLogEvery.
func (r *reporter) problem(session, zh, en string) {
	now := r.e.clk().Now()
	if session == r.warned && now.Sub(r.warnedAt) < reportLogEvery {
		return
	}
	r.warned, r.warnedAt = session, now
	warn(r.e, "%s（窗口 %s，会话 %s）", zh, r.window, session)
	_, _ = fmt.Fprintf(r.log, "%s window=%s session=%s %s\n", now.UTC().Format(time.RFC3339), r.window, session, en)
}

// nextSeq is the clock in nanoseconds, and above every seq sent for this window
// before, by this process or an earlier one. Herdr ignores a report whose seq
// is not higher than the last it recorded.
func (r *reporter) nextSeq(session string) int64 {
	path := filepath.Join(windowDir(r.e.Home, r.window), reportSeqFile)
	seq := r.e.clk().Now().UnixNano()
	if b, err := os.ReadFile(path); err == nil {
		if last, err := strconv.ParseInt(string(b), 10, 64); err == nil {
			seq = max(seq, last+1)
		}
	}
	if err := os.WriteFile(path, []byte(strconv.FormatInt(seq, 10)), 0o600); err != nil {
		r.problem(session, "没能记录报给 herdr 的序号："+err.Error(), "cannot store the seq: "+err.Error())
	}
	return seq
}

// report sends session once. 0 means it counts as reported; otherwise it is how
// long to wait before sending it again. Herdr 0.9.5 answers success to reports
// it ignores, so the pane is read back (D-688).
func (r *reporter) report(session string) time.Duration {
	path, err := r.e.LookPath(r.m.Herdr)
	h := herdr{r.e, path}
	if err == nil {
		// Without a start source herdr keeps the pane's first id; which of
		// clear, resume or compact it names makes no difference here.
		err = h.call(nil, "pane", "report-agent-session", r.pane, "--source", "herdr:claude", "--agent", "claude",
			"--agent-session-id", session, "--session-start-source", "resume", "--seq", strconv.FormatInt(r.nextSeq(session), 10))
	}
	if err != nil {
		r.problem(session, "没能把会话 id 报给 herdr："+err.Error(), "report failed: "+err.Error())
		return reportPoll
	}
	var got struct {
		Pane struct {
			Session struct {
				Value string `json:"value"`
			} `json:"agent_session"`
		} `json:"pane"`
	}
	if err := h.call(&got, "pane", "get", r.pane); err != nil {
		r.problem(session, "报告后读不回 herdr 的面板："+err.Error(), "cannot read the pane back: "+err.Error())
		return 0
	}
	if held := got.Pane.Session.Value; held != session {
		r.problem(session, fmt.Sprintf("herdr 仍记着会话 %q", held), fmt.Sprintf("mismatch: herdr holds %q", held))
		return mismatchRetry
	}
	return 0
}

// announceSession runs in `window _exec`, before the sandbox exec, with the
// unstripped environment (D-419, D-517). A resumed session is reported now. Then
// a detached follower outside the sandbox reports every later change of the
// recorded id, and this one if that failed, for as long as this process (the
// window, through the exec chain) lives. Outside herdr there is no pane and
// nothing to do. Failures only warn.
func announceSession(e Env, m machine, w Window, session string) {
	pane := envValue(e.Environ, "HERDR_PANE_ID")
	if pane == "" {
		return
	}
	r := newReporter(e, m, w.ID, pane)
	defer func() { _ = r.log.Close() }()
	last := "-"
	if session != "" {
		if r.report(session) == 0 {
			last = session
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
		r.problem(session, "没能启动向 herdr 报告会话 id 的进程："+err.Error(), "cannot start the follower: "+err.Error())
	}
}

// followSession is `window _report`: until the window's process pid is gone it
// polls the recorded session id (the SessionStart hook rewrites it on start,
// /clear and resume) and reports each id other than the last one reported,
// again until that succeeds.
func followSession(id, pane, last, pid string, e Env) error {
	n, err := strconv.Atoi(pid)
	if !validID(id) || pane == "" || strings.HasPrefix(pane, "-") || err != nil || n <= 0 || e.Alive == nil {
		return errUsage
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	r := newReporter(e, m, id, pane)
	defer func() { _ = r.log.Close() }()
	clk := e.clk()
	var tried string
	var again time.Time // when tried may be sent again
	for e.Alive(n) {
		if s, err := recordedSession(e.Home, id); err == nil && s != last && (s != tried || !clk.Now().Before(again)) {
			tried = s
			if wait := r.report(s); wait == 0 {
				last = s
			} else {
				// What herdr holds is unknown: every id is news until one succeeds.
				last, again = "-", clk.Now().Add(wait)
			}
		}
		<-clk.After(reportPoll)
	}
	return nil
}
