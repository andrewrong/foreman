package window

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/ops/wincap"
)

// A running window is pushed its mailbox (D-428), in the two ways claude and
// herdr document: the hooks of the window's own settings drain the mailbox into
// the session at every prompt and after every tool call, and an idle window is
// woken by herdr's `agent prompt`, which submits a prompt and so fires the same
// hook. The mailbox stays the record and the fallback.
const wakeText = "foreman: a note was left in your mailbox. It is shown with this prompt; if it was already shown, ignore this line."

// drainEvents are the hooks that drain the mailbox.
func drainEvents() []string { return []string{"UserPromptSubmit", "PostToolUse"} }

// drain is the hook `window _drain <id>`: it prints as additional context for
// the hook's event the pending notes, which move to delivered/, and with a
// prompt of the owner what changed of the window's text (D-726). Each is shown
// once. With nothing to show it prints nothing.
func drain(id string, e Env) error {
	if !validID(id) {
		return fmt.Errorf("窗口名 %q 无效", id)
	}
	var hook struct {
		Event string `json:"hook_event_name"`
	}
	if e.Stdin != nil {
		_ = json.NewDecoder(io.LimitReader(e.Stdin, 1<<20)).Decode(&hook)
	}
	if !slices.Contains(drainEvents(), hook.Event) {
		return nil
	}
	box := mailbox(e.Home, id)
	ns, err := box.Pending()
	if err != nil {
		return err
	}
	if len(ns) > 0 {
		if err := box.MarkSeen(ns); err != nil { // before printing: never show what cannot be recorded
			return fmt.Errorf("mailbox cannot be marked read (%d note(s) not shown): %v", len(ns), err)
		}
	}
	text := wincap.Section("These notes were left for you by foreman while you were running. Each is shown once; act on them before continuing.", ns)
	if hook.Event == "UserPromptSubmit" {
		if u := update(e, id, wincap.Cap-len(text)-1); u != "" {
			text = strings.TrimSuffix(u+"\n"+text, "\n")
		}
	}
	if err := wincap.AddContext(e.Stdout, hook.Event, text); err != nil {
		return err
	}
	_ = wincap.MarkDelivered(ns) // only works outside the sandbox; the seen marker is the record (D-434)
	return nil
}

// update is what the session of window id has to be told of its own text, in at
// most room bytes (D-726).
func update(e Env, id string, room int) string {
	return wincap.Deliver(liveDir(e, id), room, e.logf, func() (string, wincap.Text, error) {
		w, err := load(e.Home, id)
		if err != nil {
			return "", wincap.Text{}, err
		}
		m, err := loadMachine(e)
		if err != nil {
			return "", wincap.Text{}, err
		}
		now, err := windowText(e, m, w)
		return windowDir(e.Home, id), now, err
	})
}

// LeaveNote leaves text in the mailbox of window id (foremand's own notes).
func LeaveNote(e Env, id, text string) error {
	if !validID(id) {
		return fmt.Errorf("窗口名 %q 无效", id)
	}
	return leave(e, id, text)
}

// Wake submits a short prompt to the claude of window id through herdr, so an
// idle window takes a turn and its hook shows the mailbox. It runs outside
// the window's sandbox. With no pending note it sends nothing, and it sends
// nothing either when the mailbox cannot be read: a wake needs proof of a note
// (D-455, D-457). An error (unreadable mailbox, no herdr, no tab or pane of the
// window, herdr rejecting a blocked agent) means the window was not reached.
// A wake that is sent is logged with its sender and pending count.
func Wake(e Env, id string) error {
	ns, err := mailbox(e.Home, id).Pending()
	if err != nil {
		e.logf("wake window=%s skipped: mailbox unreadable: %v", id, err)
		return fmt.Errorf("mailbox of %s unreadable, no wake sent: %w", id, err)
	}
	if len(ns) == 0 {
		return nil // nothing to show: a wake would only make the window look for a note that is not there (D-455)
	}
	m, err := loadMachine(e)
	if err != nil {
		return err
	}
	path, err := e.LookPath(m.Herdr)
	if err != nil {
		return fmt.Errorf("找不到 herdr：%w", err)
	}
	h := herdr{e, path}
	var tabs struct {
		Tabs []herdrTab `json:"tabs"`
	}
	if err := h.call(&tabs, "tab", "list"); err != nil {
		return err
	}
	i := slices.IndexFunc(tabs.Tabs, func(t herdrTab) bool { return t.Label == id })
	if i < 0 {
		return errors.New("herdr 里没有标签页 " + id)
	}
	var panes struct {
		Panes []herdrPane `json:"panes"`
	}
	if err := h.call(&panes, "pane", "list", "--workspace", tabs.Tabs[i].Workspace); err != nil {
		return err
	}
	j := slices.IndexFunc(panes.Panes, func(p herdrPane) bool { return p.TabID == tabs.Tabs[i].TabID && p.Agent == "claude" })
	if j < 0 {
		return errors.New("标签页 " + id + " 里没有 claude 窗格")
	}
	e.logf("wake window=%s pane=%s pending=%d caller=%s", id, panes.Panes[j].PaneID, len(ns), callerOf(e.Environ))
	return h.call(nil, "agent", "prompt", panes.Panes[j].PaneID, wakeText)
}

// logf writes to the process logger (foremand's in the daemon), else to stderr.
func (e Env) logf(f string, a ...any) {
	switch {
	case e.Logf != nil:
		e.Logf(f, a...)
	case e.Stderr != nil:
		fmt.Fprintf(e.Stderr, f+"\n", a...)
	}
}
