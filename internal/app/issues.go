package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
)

// The foreman issue log (D-105 1): environment-class failures, which only a
// foreman development session can fix (the sandbox, the machine), kept apart
// from the pipeline's own findings. One JSON object per line in
// <home>/db/issues.jsonl: db/ is the layout's denyRead + denyWrite directory
// of foremand's own files (access.yaml), so no session can read or alter it.

const (
	issuesFile = "issues.jsonl"
	// issueLogLines is how many lines of the failing log an entry keeps.
	issueLogLines = 6
	// issueStepTTL is how long an entry of a step stays "open" in foreman
	// status; an entry of a health check stays open while the project is
	// still unhealthy.
	issueStepTTL = 24 * time.Hour
	// issueShown caps the entries foreman status lists.
	issueShown = 5
)

// issueClassEnv is the class of environment failures (D-105 1).
const issueClassEnv = "env"

// issueClassHold is the class of the entry of a technical hold (H5, H7) that
// waits for the development session (D-110 2): Command is the ask id.
const issueClassHold = "hold"

// issueEntry is one line of the issue log.
type issueEntry struct {
	Time    string   `json:"time"` // RFC 3339, UTC
	Project string   `json:"project"`
	Where   string   `json:"where"` // step id, or "health"
	Class   string   `json:"class"`
	Command string   `json:"command"`
	Head    string   `json:"head,omitempty"`
	Reason  string   `json:"reason,omitempty"` // the matched signature or infra detail
	Log     []string `json:"log,omitempty"`
}

// same is whether two entries describe the same failure: everything but the
// time and the log lines.
func (e issueEntry) same(o issueEntry) bool {
	return e.Project == o.Project && e.Where == o.Where && e.Class == o.Class && e.Command == o.Command &&
		e.Head == o.Head && e.Reason == o.Reason
}

// issueLog appends to and reads the issue log of one FOREMAN_HOME.
type issueLog struct {
	path  string
	clock clock.Clock
	log   *slog.Logger // nil: no structured record (D-108)

	mu   sync.Mutex
	last *issueEntry // the latest line, nil until read or written
	read bool
	seen map[string]bool // ask ids of the hold entries (addOnce), nil until read
}

func newIssueLog(home string, c clock.Clock) *issueLog {
	return &issueLog{path: filepath.Join(home, "db", issuesFile), clock: c}
}

// add appends e (its time is set here), unless it repeats the previous entry.
// An error is returned for the log of the daemon; it never changes a verdict.
func (l *issueLog) add(e issueEntry) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.read {
		if all := l.entriesLocked(); len(all) > 0 {
			l.last = &all[len(all)-1]
		}
		l.read = true
	}
	if l.last != nil && l.last.same(e) {
		return nil
	}
	e.Time = l.clock.Now().UTC().Format(time.RFC3339)
	if len(e.Log) > issueLogLines {
		e.Log = e.Log[len(e.Log)-issueLogLines:]
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(raw, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		l.last = &e
		if l.log != nil {
			l.log.Info("issue recorded: "+e.Class, "project", e.Project, "where", e.Where, "class", e.Class, "command", e.Command)
		}
	}
	return err
}

// addOnce appends a hold entry unless one for the same ask id (its Command)
// is already in the log, whatever was logged in between.
func (l *issueLog) addOnce(e issueEntry) error {
	l.mu.Lock()
	if l.seen == nil {
		l.seen = map[string]bool{}
		for _, x := range l.entriesLocked() {
			if x.Class == issueClassHold {
				l.seen[x.Command] = true
			}
		}
	}
	if l.seen[e.Command] {
		l.mu.Unlock()
		return nil
	}
	l.seen[e.Command] = true
	l.mu.Unlock()
	return l.add(e)
}

// entriesLocked reads every line; an unreadable line is skipped.
func (l *issueLog) entriesLocked() []issueEntry {
	f, err := os.Open(l.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []issueEntry
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var e issueEntry
		if json.Unmarshal(sc.Bytes(), &e) == nil && e.Class != "" {
			out = append(out, e)
		}
	}
	return out
}

// entries lists the log, oldest first.
func (l *issueLog) entries() []issueEntry {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.entriesLocked()
}

// logLines is the tail of a log as the lines an entry keeps.
func logLines(s string) []string {
	var out []string
	for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
		if strings.TrimSpace(l) != "" {
			out = append(out, l)
		}
	}
	if len(out) > issueLogLines {
		out = out[len(out)-issueLogLines:]
	}
	return out
}

// lines is the "foreman 自身问题" section of `foreman status` (Chinese, for
// the owner): the latest of each distinct open failure, newest first, at most
// issueShown. unhealthy says whether a project's health gate is closed now. nil
// when nothing is open.
func (l *issueLog) lines(unhealthy func(project string) bool) []string {
	all := l.entries()
	now := l.clock.Now()
	var open []issueEntry
	for i := len(all) - 1; i >= 0; i-- {
		e := all[i]
		if e.Class != issueClassEnv || slices.ContainsFunc(open, e.same2) {
			continue
		}
		if e.Where == "health" {
			if !unhealthy(e.Project) {
				continue
			}
		} else if at, err := time.Parse(time.RFC3339, e.Time); err != nil || now.Sub(at) > issueStepTTL {
			continue
		}
		open = append(open, e)
		if len(open) == issueShown {
			break
		}
	}
	var out []string
	for _, e := range open {
		where := "步骤 " + e.Where
		if e.Where == "health" {
			where = "体检"
		}
		out = append(out, fmt.Sprintf("项目 %s %s：沙箱或环境问题（%s），命令 %s", e.Project, where, e.Reason, e.Command))
		for _, l := range e.Log {
			out = append(out, "  "+l)
		}
	}
	if len(out) > 0 {
		out = append(out, "  这类问题由 foreman 开发会话处理，无需回复")
	}
	return out
}

// same2 matches on what identifies a failure for display, ignoring the head:
// the same command failing the same way at a new commit is still one problem.
func (e issueEntry) same2(o issueEntry) bool {
	return e.Project == o.Project && e.Where == o.Where && e.Class == o.Class && e.Command == o.Command
}

// IssueLines are the open foreman issues, for `foreman status`.
func (a *App) IssueLines() []string {
	if a.issues == nil {
		return nil
	}
	return a.issues.lines(func(project string) bool {
		for _, p := range a.Projects {
			if p.ProjectID == project && p.health != nil {
				return !p.health.Open()
			}
		}
		return false
	})
}
