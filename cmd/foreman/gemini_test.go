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
	"github.com/andrewrong/foreman/internal/ops/window"
)

// A requirement window runs foreman gemini; the real socket server and the real
// app hook carry the prompt to a fake gemini child and the reply comes back on
// stdout. A project that has not enabled it is refused in Chinese, and the audit
// line never holds the prompt (D-426).
// test:window-gemini-end-to-end (D-426)
func TestWindowGeminiEndToEnd(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmg")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_ROLE", "req-a")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	var wout, werr bytes.Buffer
	env := window.Env{Home: home, Cwd: t.TempDir(), UserHome: t.TempDir(), Stdout: &wout, Stderr: &werr}
	if code := window.Main([]string{"add", "req-a", "--project", "proj-a"}, env); code != 0 {
		t.Fatalf("window add: %d %s", code, werr.String())
	}
	fake := filepath.Join(t.TempDir(), "gemini")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\necho \"args: $*\"\ncat\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	enabled := false
	projects := func(name string) (schema.Project, bool) {
		if name != "proj-a" {
			return schema.Project{}, false
		}
		var p schema.Project
		p.Window = schema.ProjectWindow{GeminiEnabled: enabled, GeminiMaxPromptBytes: 100000, GeminiTimeout: schema.Duration(time.Minute), GeminiPerHour: 5}
		return p, true
	}
	var logs bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	src := server.Source{WindowCap: app.WindowCap(home, clock.NewFake(time.Unix(1_800_000_000, 0)), projects, gemini.Consult{Command: fake}, log)}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })

	do := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := run(args, &out, &errb)
		return code, out.String(), errb.String()
	}
	if code, _, e := do("gemini", "secret-question"); code != 1 || !strings.Contains(e, "没有开启") {
		t.Errorf("disabled: %d %q", code, e)
	}
	enabled = true
	code, out, e := do("gemini", "-m", "m1", "secret-question")
	if code != 0 || !strings.Contains(out, "-m m1") || !strings.Contains(out, "secret-question") {
		t.Fatalf("enabled: %d %q %q", code, out, e)
	}
	l := logs.String()
	if strings.Contains(l, "secret-question") || strings.Count(l, "window_capability") != 2 ||
		!strings.Contains(l, "outcome=ok") || !strings.Contains(l, "outcome=disabled") || !strings.Contains(l, "project=proj-a") {
		t.Errorf("audit log: %q", l)
	}
}
