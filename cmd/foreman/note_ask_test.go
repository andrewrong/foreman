package main

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// test:note-ask-flag-reaches-daemon (D-516)
func TestNoteAskFlagReachesDaemon(t *testing.T) {
	var got []string
	do := noteDaemon(t, "owner-main", &server.NoteHooks{Add: func(_ context.Context, from, text, askID string) (string, error) {
		got = append(got, from+"|"+text+"|"+askID)
		return "ok", nil
	}})
	for _, args := range [][]string{{"note", "--ask", "Q-1", "[需审批]", "go"}, {"note", "add", "--ask=Q-2", "b"}, {"note", "c"}} {
		do(args...)
	}
	if want := "owner-main|[需审批] go|Q-1 owner-main|b|Q-2 owner-main|c|"; strings.Join(got, " ") != want {
		t.Fatalf("daemon saw %q", got)
	}
	if code, _, _ := do("note", "--bogus", "x"); code != 2 || len(got) != 3 {
		t.Errorf("unknown flag: code %d, filed %d", code, len(got))
	}
}

// test:note-decide-flag-reaches-daemon (D-528)
func TestNoteDecideFlagReachesDaemon(t *testing.T) {
	var got string
	do := noteDaemon(t, "owner-main", &server.NoteHooks{Ask: func(_ context.Context, from, q string, opts []server.NoteOption) (string, error) {
		got = from + "|" + q + "|" + opts[0].ID + opts[0].Label + "|" + opts[len(opts)-1].ID
		return "已发出", nil
	}})
	if code, out, _ := do("note", "--decide", "部署吗", "--option", "go=部署", "--option=wait=再等等"); code != 0 || !strings.Contains(out, "已发出") || got != "owner-main|部署吗|go部署|wait" {
		t.Fatalf("code %d out %q got %q", code, out, got)
	}
}

// test:note-help-files-nothing (D-528)
func TestNoteHelpFilesNothing(t *testing.T) {
	if code, out, e := noteDaemon(t, "owner-main", &server.NoteHooks{})("note", "--help"); code != 0 || !strings.Contains(out, "usage: foreman note") || e != "" {
		t.Errorf("code %d out %q err %q", code, out, e)
	}
}
