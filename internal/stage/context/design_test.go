package context

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/harness/claude"
	"github.com/andrewrong/foreman/internal/resource/gate"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func withDesign(role, shell string) Input {
	in := sample()
	in.Role = role
	in.Shell = shell
	for _, r := range []DesignRef{
		{Name: "home.html", Note: "design source"},
		{Name: "home.png", Note: "home page at 1280x800"},
	} {
		in.Design = append(in.Design, WithDesignPaths("/run/r1", "/var/attach/R-1", r))
	}
	return in
}

// test:context-names-design-attachments (D-524): both roles are told where
// the attached design files are; with a headless shell configured they get the
// render command and are told to compare screenshots, the reviewer to judge
// the match; without one they are told rendering is unavailable.
func TestContextNamesDesignAttachments(t *testing.T) {
	const shell = "/opt/shell/chrome-headless-shell"
	coder := Render(withDesign("coder", shell))
	at := idx(coder, "## Design attachments")
	if at < 0 {
		t.Fatalf("no design section:\n%s", coder)
	}
	sec := coder[at:]
	for _, want := range []string{"/run/r1/design/home.html", "/run/r1/design/home.png", "home page at 1280x800", shell, "--no-sandbox", "--screenshot=", "--window-size=", "compare"} {
		if !strings.Contains(sec, want) {
			t.Errorf("coder design section lacks %q:\n%s", want, sec)
		}
	}
	rev := Render(withDesign("reviewer", shell))
	for _, want := range []string{"## Design attachments", "/run/r1/design/home.png", shell, "finding"} {
		if !strings.Contains(rev, want) {
			t.Errorf("reviewer context lacks %q:\n%s", want, rev)
		}
	}
	off := Render(withDesign("coder", ""))
	if !strings.Contains(off, "/run/r1/design/home.png") || !strings.Contains(off, "not available") || strings.Contains(off, "--screenshot=") {
		t.Errorf("without a shell the section must say rendering is unavailable and give no command:\n%s", off)
	}
	if plain := Render(sample()); strings.Contains(plain, "Design attachments") {
		t.Error("a requirement without design got the section")
	}
}

// test:prepare-writes-design-attachments (D-524): Prepare copies each stored
// attachment into the run directory byte for byte; one that is gone from the
// store does not stop the session.
func TestPrepareWritesDesignAttachments(t *testing.T) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	ad, err := claude.New(&gate.Lease{}, claude.Config{})
	if err != nil {
		t.Fatal(err)
	}
	env := Env{Adapter: ad, Launcher: launch.Launcher{SrtPath: "srt"}, Policy: policy.Inputs{ForemanHome: t.TempDir(), Path: "/usr/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@example.invalid", DefaultBranch: "main"}}}
	dir, err := os.MkdirTemp("", "in")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	store := t.TempDir()
	png := []byte("\x89PNG\r\n\x1a\nbytes")
	if err := os.WriteFile(filepath.Join(store, "home.png"), png, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = env.Prepare(context.Background(), Request{SessionRepo: t.TempDir(), RunID: "r1", Role: "coder", Model: "m", RunDir: dir,
		Prompt: "P", Context: "C", Design: []DesignRef{WithDesignPaths(dir, store, DesignRef{Name: "home.png"}), WithDesignPaths(dir, store, DesignRef{Name: "gone.html"})}})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "design", "home.png")); err != nil || string(b) != string(png) {
		t.Errorf("attachment file: %q, %v", b, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "design", "gone.html")); err == nil {
		t.Error("a missing attachment left a file")
	}
}

// test:context-headless-shell-rules (D-712): a session that may render is told
// the flags that work in its sandbox, one context per launch and never the
// system Chrome, with or without an attached design.
func TestContextHeadlessShellRules(t *testing.T) {
	const shell = "/opt/shell/chrome-headless-shell"
	for _, role := range []string{"coder", "reviewer"} {
		plain := sample()
		plain.Role, plain.Shell = role, shell
		for heading, in := range map[string]Input{"## Design attachments": withDesign(role, shell), "## Headless browser": plain} {
			got := Render(in)
			at := idx(got, heading)
			if at < 0 {
				t.Fatalf("%s: no %s:\n%s", role, heading, got)
			}
			for _, want := range []string{shell + " --no-sandbox --single-process", "executablePath: '" + shell + "', args: ['--no-sandbox', '--single-process']", "one context per launch", "Never start the system Chrome"} {
				if !strings.Contains(got[at:], want) {
					t.Errorf("%s %s lacks %q:\n%s", role, heading, want, got[at:])
				}
			}
		}
	}
	if got := Render(sample()); strings.Contains(got, "Headless browser") {
		t.Error("no shell configured, yet the section is there")
	}
}
