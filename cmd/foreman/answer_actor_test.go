package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/ops/window"
)

// answerDaemon serves a daemon whose answers are recorded as "<q> <o> by=<by> reason=<r>".
func answerDaemon(t *testing.T, home string) *[]string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	src := server.Source{Answer: func(_ context.Context, q, o, by, reason string) (string, error) {
		calls = append(calls, q+" "+o+" by="+by+" reason="+reason)
		return "已回答 " + q, nil
	}, WindowNote: func(_ context.Context, project, from, text string) (string, error) {
		// what foremand does: it, not the caller, writes under FOREMAN_HOME
		ids, err := window.LeaveForProject(window.Env{Home: home, Environ: []string{"FOREMAN_CALLER=" + from}}, project, text)
		return strings.Join(ids, "、"), err
	}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })
	return &calls
}

func writeWindow(t *testing.T, home, id, kind, project string) {
	t.Helper()
	dir := filepath.Join(home, "windows", id)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := "kind = \"" + kind + "\"\nproject = \"" + project + "\"\ncwd = \"" + dir + "\"\n"
	if err := os.WriteFile(filepath.Join(dir, "window.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func mailboxText(t *testing.T, home, id string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "windows", id, "mailbox", "*.note"))
	var b strings.Builder
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
	}
	return b.String()
}

// test:answer-by-window-needs-reason (D-387): a window answering for the owner
// must give a reason; with it the daemon learns who and why, and the project's
// requirement window gets a note; the owner's own answer needs neither.
func TestAnswerByWindowNeedsReason(t *testing.T) {
	home, err := os.MkdirTemp("", "fh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	calls := answerDaemon(t, home)
	writeWindow(t, home, "opt-req", "req", "opt-desk")
	writeWindow(t, home, "other-req", "req", "other")
	writeWindow(t, home, "main", "dev", "")

	var out, errb bytes.Buffer
	t.Setenv("FOREMAN_CALLER", "owner-main")
	if code := run([]string{"answer", "Q-opt-desk-3", "raise"}, &out, &errb); code != 2 || len(*calls) != 0 {
		t.Fatalf("no reason: code %d, calls %q, want usage error and nothing answered", code, *calls)
	}
	out.Reset()
	errb.Reset()
	if code := run([]string{"answer", "Q-opt-desk-3", "raise", "--reason", "cap was too tight"}, &out, &errb); code != 0 {
		t.Fatalf("with reason: code %d, stderr %q", code, errb.String())
	}
	if got := strings.Join(*calls, "/"); got != "Q-opt-desk-3 raise by=owner-main reason=cap was too tight" {
		t.Errorf("daemon saw %q", got)
	}
	note := mailboxText(t, home, "opt-req")
	for _, want := range []string{"Q-opt-desk-3", "raise", "owner-main", "cap was too tight"} {
		if !strings.Contains(note, want) {
			t.Errorf("note for the project's window lacks %q: %q", want, note)
		}
	}
	if n := mailboxText(t, home, "other-req") + mailboxText(t, home, "main"); n != "" {
		t.Errorf("other windows got a note: %q", n)
	}
	if !strings.Contains(out.String(), "opt-req") {
		t.Errorf("stdout %q does not say who was told", out.String())
	}

	// the owner's own terminal: no caller, no reason, no note
	t.Setenv("FOREMAN_CALLER", "")
	before := mailboxText(t, home, "opt-req")
	if code := run([]string{"answer", "Q-opt-desk-4", "stay"}, &out, &errb); code != 0 {
		t.Fatalf("owner answer: code %d, stderr %q", code, errb.String())
	}
	if got := (*calls)[len(*calls)-1]; got != "Q-opt-desk-4 stay by= reason=" {
		t.Errorf("owner answer reached the daemon as %q", got)
	}
	if mailboxText(t, home, "opt-req") != before {
		t.Error("the owner's own answer left a note")
	}
}

// test:foreman-home-from-binary (D-387): without FOREMAN_HOME the home is the
// parent of services/foreman that holds the running binary, also when the
// binary was reached through the current symlink; elsewhere it is an error.
func TestForemanHomeFromBinary(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "fh")
	rel := filepath.Join(home, "services", "foreman", "releases", "abc123", "bin")
	if err := os.MkdirAll(rel, 0o700); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rel, "foreman"), raw, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc123"), filepath.Join(home, "services", "foreman", "current")); err != nil {
		t.Fatal(err)
	}
	writeWindow(t, home, "p0-req", "req", "p0")

	runBin := func(bin string, args ...string) (string, string, error) {
		cmd := exec.Command(bin, args...)
		cmd.Env = []string{"FOREMAN_TEST_RUN=1", "HOME=" + root, "PATH=" + os.Getenv("PATH")}
		var o, e bytes.Buffer
		cmd.Stdout, cmd.Stderr = &o, &e
		err := cmd.Run()
		return o.String(), e.String(), err
	}
	for _, bin := range []string{
		filepath.Join(home, "services", "foreman", "current", "bin", "foreman"),
		filepath.Join(rel, "foreman"),
	} {
		out, errs, err := runBin(bin, "window", "list")
		if err != nil || !strings.Contains(out, "p0-req") {
			t.Errorf("%s: window list = %q (stderr %q, err %v), want the window under the derived home", bin, out, errs, err)
		}
	}
	_, errs, err := runBin(self, "window", "list")
	if err == nil || !strings.Contains(errs, "FOREMAN_HOME") {
		t.Errorf("outside the service layout: err %v, stderr %q, want the FOREMAN_HOME error", err, errs)
	}
}

// A window's own sandbox cannot write under FOREMAN_HOME (D-373, D-374), so the
// answering process must not write the note itself: it hands project, sender
// and text to the daemon, which owns the mailboxes (D-421).
// test:answer-note-goes-through-daemon (D-421)
func TestAnswerNoteGoesThroughDaemon(t *testing.T) {
	home, err := os.MkdirTemp("", "fh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	writeWindow(t, home, "pair-req", "req", "pairfob")
	writeWindow(t, home, "pair-req2", "req", "pairfob")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	src := server.Source{
		Answer: func(_ context.Context, q, o, by, reason string) (string, error) { return "已回答 " + q, nil },
		WindowNote: func(_ context.Context, project, from, text string) (string, error) {
			got = append(got, project+"|"+from+"|"+text)
			return "pair-req、pair-req2", nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(func() { cancel(); <-done })

	// What the sandbox does to the caller: windows/ cannot be written.
	locked := []string{filepath.Join(home, "windows", "pair-req"), filepath.Join(home, "windows", "pair-req2"), filepath.Join(home, "windows")}
	for _, d := range locked {
		if err := os.Chmod(d, 0o500); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, d := range slices.Backward(locked) {
			_ = os.Chmod(d, 0o700)
		}
	})

	var out, errb bytes.Buffer
	t.Setenv("FOREMAN_CALLER", "owner-main")
	if code := run([]string{"answer", "Q-pairfob-5", "drop", "--reason", "not needed"}, &out, &errb); code != 0 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	if strings.Contains(errb.String(), "留言失败") {
		t.Errorf("the note failed: %q", errb.String())
	}
	if len(got) != 1 || !strings.HasPrefix(got[0], "pairfob|owner-main|") ||
		!strings.Contains(got[0], "Q-pairfob-5") || !strings.Contains(got[0], "not needed") {
		t.Errorf("daemon was handed %q", got)
	}
	if !strings.Contains(out.String(), "pair-req、pair-req2") {
		t.Errorf("stdout %q does not say who was told", out.String())
	}
}
