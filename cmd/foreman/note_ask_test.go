package main

import (
	"bytes"
	"context"
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// `foreman note --ask Q-id <text>` hands the ask id to the daemon next to the
// text, so the owner's phone notice can carry that ask's buttons (D-516).
// test:note-ask-flag-reaches-daemon (D-516)
func TestNoteAskFlagReachesDaemon(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_CALLER", "owner-main")
	if err := os.MkdirAll(home+"/db", 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var got [][3]string
	src := server.Source{Notes: &server.NoteHooks{
		Add: func(_ context.Context, from, text, askID string) (string, error) {
			got = append(got, [3]string{from, text, askID})
			return "已留言 #1，已通知 owner", nil
		},
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	do := func(args ...string) int {
		var out, errb bytes.Buffer
		return run(args, &out, &errb)
	}

	if code := do("note", "--ask", "Q-optdesk-120", "[需审批]", "resume or drop"); code != 0 {
		t.Fatalf("note --ask: code %d", code)
	}
	if code := do("note", "add", "--ask=Q-optdesk-121", "second"); code != 0 {
		t.Fatalf("note add --ask=: code %d", code)
	}
	if code := do("note", "no flag here"); code != 0 {
		t.Fatalf("plain note: code %d", code)
	}
	want := [][3]string{
		{"owner-main", "[需审批] resume or drop", "Q-optdesk-120"},
		{"owner-main", "second", "Q-optdesk-121"},
		{"owner-main", "no flag here", ""},
	}
	if len(got) != len(want) {
		t.Fatalf("daemon saw %q", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("note %d: %q, want %q", i, got[i], want[i])
		}
	}
	for _, args := range [][]string{{"note", "--ask"}, {"note", "--ask", "Q-x"}, {"note", "--ask", "   ", "text"}} {
		if code := do(args...); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
}
