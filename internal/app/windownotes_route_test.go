package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// The daemon writes the notes a sandboxed window cannot (D-421): a note posted
// over the real socket lands in the mailbox of every requirement window of the
// project, signed by the sender, and nowhere else.
// test:window-note-route-writes-mailboxes (D-421)
func TestWindowNoteRouteWritesMailboxes(t *testing.T) {
	home := shortDir(t)
	for id, project := range map[string]string{"pair-req": "pairfob", "pair-req2": "pairfob", "other-req": "other"} {
		dir := filepath.Join(home, "windows", id)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		toml := "kind = \"req\"\nproject = \"" + project + "\"\ncwd = \"" + dir + "\"\n"
		if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte(toml), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, ln, server.Source{WindowNote: WindowNote(home)}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })

	reply, err := client.WindowNote(ctx, server.SocketPath(home), "pairfob", "pair-req", "owner said drop")
	if err != nil || reply != "pair-req、pair-req2" {
		t.Fatalf("reply %q, %v", reply, err)
	}
	for _, id := range []string{"pair-req", "pair-req2"} {
		b, err := os.ReadFile(filepath.Join(home, "windows", id, "mailbox", "000001.note"))
		if err != nil || !strings.HasPrefix(string(b), "from: pair-req\n") || !strings.Contains(string(b), "owner said drop") {
			t.Errorf("%s mailbox: %q, %v", id, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(home, "windows", "other-req", "mailbox")); err == nil {
		t.Error("another project's window got a mailbox")
	}
	// The recipient sees it: `window list` counts the unread note.
	var out strings.Builder
	e := window.Env{Home: home, UserHome: t.TempDir(), Stdout: &out, Stderr: &out,
		LookPath: func(string) (string, error) { return "", os.ErrNotExist },
		Output:   func(string, ...string) ([]byte, error) { return []byte("[]"), nil }}
	_ = window.Main([]string{"list"}, e)
	if !strings.Contains(out.String(), "留言 1") {
		t.Errorf("window list does not show the note:\n%s", out.String())
	}
	if reply, err := client.WindowNote(ctx, server.SocketPath(home), "unknown", "x", "y"); err != nil || reply != "" {
		t.Errorf("project without windows: %q, %v", reply, err)
	}
}
