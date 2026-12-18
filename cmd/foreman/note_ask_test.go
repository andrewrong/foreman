package main

import (
	"context"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// `foreman note --ask Q-id <text>` hands the ask id to the daemon next to the
// text, so the owner's phone notice can carry that ask's buttons (D-516).
// test:note-ask-flag-reaches-daemon (D-516)
func TestNoteAskFlagReachesDaemon(t *testing.T) {
	var got [][3]string
	do := noteDaemon(t, "owner-main", &server.NoteHooks{
		Add: func(_ context.Context, from, text, askID string) (string, error) {
			got = append(got, [3]string{from, text, askID})
			return "ok", nil
		},
	})
	for _, args := range [][]string{
		{"note", "--ask", "Q-optdesk-120", "[需审批]", "resume or drop"},
		{"note", "add", "--ask=Q-optdesk-121", "second"},
		{"note", "no flag here"},
	} {
		if code, _, e := do(args...); code != 0 {
			t.Fatalf("%v: code %d %q", args, code, e)
		}
	}
	want := [][3]string{
		{"owner-main", "[需审批] resume or drop", "Q-optdesk-120"},
		{"owner-main", "second", "Q-optdesk-121"},
		{"owner-main", "no flag here", ""},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] {
		t.Fatalf("daemon saw %q, want %q", got, want)
	}
	for _, args := range [][]string{{"note", "--ask"}, {"note", "--ask", "Q-x"}, {"note", "--ask", "   ", "text"}} {
		if code, _, _ := do(args...); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
}
