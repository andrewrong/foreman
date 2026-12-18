package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// foreman note runs from inside a requirement window: FOREMAN_HOME reaches the
// daemon socket, FOREMAN_CALLER names the window (D-378).
// test:main-note-cli (D-378)
func TestMainNoteCli(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmn")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_CALLER", "optdesk")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var added [][2]string
	var doneIDs []int64
	open := ""
	src := server.Source{Notes: &server.NoteHooks{
		Add: func(_ context.Context, from, text, _ string) (string, error) {
			added = append(added, [2]string{from, text})
			open = "#1  来自 " + from + "\n    " + text
			return "已留言 #1，已通知 owner", nil
		},
		List: func(context.Context) (string, error) { return open, nil },
		Done: func(_ context.Context, id int64) (string, error) {
			doneIDs = append(doneIDs, id)
			open = ""
			return "留言 #1 已标记为处理完成", nil
		},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })

	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, out, e := do("note", "list"); code != 0 || !strings.Contains(out, "没有未处理的留言") {
		t.Errorf("empty list: %d %q %q", code, out, e)
	}
	// Words after note (or note add) are one text; the window name is the caller.
	if code, out, e := do("note", "status", "hangs", "after", "restart"); code != 0 || !strings.Contains(out, "已留言 #1") {
		t.Errorf("note <text>: %d %q %q", code, out, e)
	}
	if code, _, e := do("note", "add", "second note"); code != 0 {
		t.Errorf("note add: %d %q", code, e)
	}
	if len(added) != 2 || added[0] != [2]string{"optdesk", "status hangs after restart"} || added[1] != [2]string{"optdesk", "second note"} {
		t.Errorf("daemon saw %q", added)
	}
	if code, out, _ := do("note", "list"); code != 0 || !strings.Contains(out, "来自 optdesk") {
		t.Errorf("list: %d %q", code, out)
	}
	if code, out, e := do("note", "done", "1"); code != 0 || !strings.Contains(out, "处理完成") || len(doneIDs) != 1 || doneIDs[0] != 1 {
		t.Errorf("done: %d %q %q %v", code, out, e, doneIDs)
	}
	for _, args := range [][]string{{"note"}, {"note", "done"}, {"note", "done", "x"}, {"note", "list", "extra"}, {"note", "add"}} {
		if code, _, _ := do(args...); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
	// The caller falls back to FOREMAN_ROLE, then to a visible "unknown".
	t.Setenv("FOREMAN_CALLER", "")
	t.Setenv("FOREMAN_ROLE", "p0-req")
	added = nil
	do("note", "x")
	if len(added) != 1 || added[0][0] != "p0-req" {
		t.Errorf("fallback caller: %q", added)
	}
}

// The window command reads main's open notes from the daemon socket; a daemon
// that is not running is an error the window reports, not a crash (D-378).
// test:window-notes-from-daemon (D-378)
func TestWindowNotesFromDaemon(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmw")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := daemonNotes(home); err == nil {
		t.Error("no daemon: expected an error")
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	src := server.Source{Notes: &server.NoteHooks{
		List: func(context.Context) (string, error) { return "#4  来自 optdesk\n    restart hangs", nil },
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	got, err := daemonNotes(home)
	if err != nil || !strings.Contains(got, "#4") || !strings.Contains(got, "restart hangs") {
		t.Errorf("notes = %q, %v", got, err)
	}
}
