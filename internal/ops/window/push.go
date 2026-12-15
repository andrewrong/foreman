package window

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// A running window is pushed its mailbox (D-428), in the two ways claude and
// herdr document: the hooks of the window's own settings drain the mailbox into
// the session at every prompt and after every tool call, and an idle window is
// woken by herdr's `agent prompt`, which submits a prompt and so fires the same
// hook. The mailbox stays the record and the fallback.
const wakeText = "foreman: a note was left in your mailbox. It is shown with this prompt; if it was already shown, ignore this line."

// drainEvents are the hooks that drain the mailbox.
func drainEvents() []string { return []string{"UserPromptSubmit", "PostToolUse"} }

// drain is the hook `window _drain <id>`: it prints the pending notes as
// additional context for the hook's event and moves them to delivered/, so a
// note is shown once. With nothing pending it prints nothing.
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
	ns, err := pending(e.Home, id)
	if err != nil || len(ns) == 0 {
		return err
	}
	if err := markSeen(e.Home, id, ns); err != nil { // before printing: never show what cannot be recorded
		return fmt.Errorf("mailbox cannot be marked read (%d note(s) not shown): %v", len(ns), err)
	}
	var b strings.Builder
	b.WriteString("## Mailbox\n\nThese notes were left for you by foreman while you were running. Each is shown once; act on them before continuing.\n")
	for i, n := range ns {
		fmt.Fprintf(&b, "\n### Note %d, from %s, %s\n\n%s\n", i+1, n.from, n.at, n.text)
	}
	out := map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": hook.Event, "additionalContext": b.String()}}
	if err := json.NewEncoder(e.Stdout).Encode(out); err != nil {
		return err
	}
	_ = markDelivered(ns) // only works outside the sandbox; the seen marker is the record (D-434)
	return nil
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
	ns, err := pending(e.Home, id)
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
