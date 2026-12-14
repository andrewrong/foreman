package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/harness/gemini"
)

// foreman gemini runs through the real socket server and app hook into a fake
// gemini child; a project that has not enabled it is refused, and the audit
// lines never hold the prompt (D-426).
// test:window-gemini-end-to-end (D-426)
func TestWindowGeminiEndToEnd(t *testing.T) {
	home, _ := os.MkdirTemp("/tmp", "fmg")
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_ROLE", "req-a")
	writeWindow(t, home, "req-a", "req", "proj-a")
	fake := filepath.Join(t.TempDir(), "gemini")
	os.WriteFile(fake, []byte("#!/bin/sh\necho \"args: $*\"\ncat\n"), 0o755)
	var p schema.Project
	p.Window = schema.ProjectWindow{GeminiMaxPromptBytes: 100000, GeminiTimeout: schema.Duration(time.Minute), GeminiPerHour: 5}
	var logs bytes.Buffer
	hook := app.WindowCap(home, clock.NewFake(time.Unix(1_800_000_000, 0)), func(string) (schema.Project, bool) { return p, true },
		gemini.Consult{Command: fake}, slog.New(slog.NewTextHandler(&logs, nil)))
	os.MkdirAll(filepath.Join(home, "db"), 0o700)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, server.Source{WindowCap: hook}.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		return run(args, &out, &errb), out.String(), errb.String()
	}
	if code, _, e := do("gemini", "secret-question"); code != 1 || !strings.Contains(e, "没有开启") {
		t.Errorf("disabled: %d %q", code, e)
	}
	p.Window.GeminiEnabled = true
	if code, out, e := do("gemini", "-m", "m1", "secret-question"); code != 0 || !strings.Contains(out, "-m m1") || !strings.Contains(out, "secret-question") {
		t.Fatalf("enabled: %d %q %q", code, out, e)
	}
	if l := logs.String(); strings.Contains(l, "secret-question") || !strings.Contains(l, "outcome=ok") || !strings.Contains(l, "outcome=disabled") || !strings.Contains(l, "project=proj-a") {
		t.Errorf("audit log: %q", l)
	}
}
