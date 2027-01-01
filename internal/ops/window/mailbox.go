package window

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

// The mailbox of a window (D-387) is wincap's; here is who may leave what in it.
const (
	mailboxDir   = wincap.MailboxDir
	deliveredDir = wincap.DeliveredDir
	seenFile     = wincap.SeenFile
	archiveDir   = "state-archive" // old state.md history the window may write (D-577)
	maxNoteBytes = 64 << 10
	ownerCaller  = "owner"
	callerEnv    = "FOREMAN_CALLER"
)

func callerOf(environ []string) string {
	for _, kv := range slices.Backward(environ) {
		if v, ok := strings.CutPrefix(kv, callerEnv+"="); ok {
			if v = strings.Join(strings.Fields(v), "-"); v != "" {
				return v
			}
		}
	}
	return ownerCaller
}

func mailbox(home, id string) wincap.Mailbox { return wincap.Mailbox(windowDir(home, id)) }

// leave stores one note for window id in the caller's name.
func leave(e Env, id, text string) error {
	return mailbox(e.Home, id).Leave(callerOf(e.Environ), text)
}

// noteCmd is `foreman window note <id> <text|->`.
func noteCmd(args []string, e Env) error {
	if len(args) != 2 {
		return errUsage
	}
	id, text := args[0], args[1]
	if _, err := load(e.Home, id); err != nil {
		return err
	}
	if text == "-" {
		b, err := io.ReadAll(io.LimitReader(e.Stdin, maxNoteBytes+1))
		if err != nil {
			return err
		}
		text = string(b)
	}
	if text = strings.TrimSpace(text); text == "" {
		return errors.New("留言内容是空的")
	}
	if len(text) > maxNoteBytes {
		return fmt.Errorf("留言太长（上限 %d 字节）", maxNoteBytes)
	}
	if err := leave(e, id, text); err != nil {
		return err
	}
	fmt.Fprintf(e.Stdout, "已给窗口 %s 留言，它下次启动时会收到\n", id)
	return nil
}

// LeaveForProject leaves text as a note for every requirement window of project
// and returns their ids; none is not an error. foremand uses it (D-421: a sandboxed
// window cannot write the mailbox, so foreman answer asks the daemon) to tell a
// project's window what was decided in its name (D-387).
func LeaveForProject(e Env, project, text string) ([]string, error) {
	ws, err := windows(e.Home)
	if err != nil {
		return nil, err
	}
	var ids []string
	for _, w := range ws {
		if w.Kind != kindReq || w.Project != project {
			continue
		}
		if err := leave(e, w.ID, text); err != nil {
			return ids, err
		}
		ids = append(ids, w.ID)
	}
	return ids, nil
}

// ProjectOf is the project of requirement window id, read from the registry:
// the daemon trusts it, not the caller's word (D-426). A development window, a
// window without a project and an unknown name have none.
func ProjectOf(home, id string) (string, error) {
	w, err := load(home, id)
	switch {
	case err != nil:
		return "", err
	case w.Kind != kindReq || w.Project == "":
		return "", fmt.Errorf("窗口 %s 不是带项目的需求窗口", id)
	}
	return w.Project, nil
}
