package quota

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/agy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// A window's call goes over the real socket into the app hook and a fake
// agy child; a project that has not enabled it is refused, and the audit
// lines never hold the prompt (D-426).
// test:window-agy-end-to-end (D-426)
func TestWindowAgyEndToEnd(t *testing.T) {
	home, _ := os.MkdirTemp(testkit.ShortRoot(), "fmg")
	t.Cleanup(func() { os.RemoveAll(home) })
	dir := filepath.Join(home, "windows", "req-a")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "window.toml"), []byte("kind = \"req\"\nproject = \"proj-a\"\ncwd = \""+dir+"\"\n"), 0o600)
	fake := filepath.Join(t.TempDir(), "agy")
	os.WriteFile(fake, []byte("#!/bin/sh\nprintf '{\"response\":\"args: %s\"}' \"$(echo \"$*\" | tr -d '\\n\"')\"\n"), 0o755)
	var p schema.Project
	p.Window = schema.ProjectWindow{AgyMaxPromptBytes: 100000, AgyTimeout: schema.Duration(time.Minute), AgyPerHour: 5}
	var logs bytes.Buffer
	hook := app.WindowCap(home, clock.NewFake(time.Unix(1_800_000_000, 0)), func(string) (schema.Project, bool) { return p, true },
		agy.Consult{Command: fake}, slog.New(slog.NewTextHandler(&logs, nil)))
	os.MkdirAll(filepath.Join(home, "db"), 0o700)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, server.Source{WindowCap: hook}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	call := func(model string) (string, error) {
		return client.WindowCap(ctx, server.SocketPath(home), "req-a", "agy", model, "secret-question")
	}
	if _, err := call(""); err == nil || !strings.Contains(err.Error(), "没有开启") {
		t.Errorf("disabled: %v", err)
	}
	p.Window.AgyEnabled = true
	if out, err := call("m1"); err != nil || !strings.Contains(out, "--model m1") || !strings.Contains(out, "secret-question") {
		t.Fatalf("enabled: %q %v", out, err)
	}
	if l := logs.String(); strings.Contains(l, "secret-question") || !strings.Contains(l, "outcome=ok") || !strings.Contains(l, "outcome=disabled") || !strings.Contains(l, "project=proj-a") {
		t.Errorf("audit log: %q", l)
	}
}
