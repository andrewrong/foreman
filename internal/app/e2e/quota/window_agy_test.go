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
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// agyRig is one requirement window of proj-a asking over the real socket, with
// a fake agy behind a fake srt that records what it was started with.
type agyRig struct {
	t         *testing.T
	home, rec string
	agyHome   string
	cfg       app.Config
	window    schema.RuntimeWindow
	project   schema.Project
	logs      bytes.Buffer
	ctx       context.Context
}

func newAgyRig(t *testing.T) *agyRig {
	home, _ := os.MkdirTemp(testkit.ShortRoot(), "fmg")
	t.Cleanup(func() { os.RemoveAll(home) })
	r := &agyRig{t: t, home: home, rec: t.TempDir(), agyHome: t.TempDir()}
	tools := t.TempDir()
	r.write(filepath.Join(home, "windows", "req-a", "window.toml"), "kind = \"req\"\nproject = \"proj-a\"\ncwd = \""+home+"\"\n", 0o600)
	r.write(filepath.Join(home, "config", "sensitive-terms.txt"), "zebrawood\n", 0o600)
	r.write(filepath.Join(home, "config", "projects", "proj-a.terms.txt"), "quokkafarm\n", 0o600)
	// node gets: [--import x] srt --settings <file> -- program args.
	r.write(filepath.Join(tools, "node"), "#!/bin/sh\nwhile [ \"$1\" != -- ]; do [ \"$1\" = --settings ] && cp \"$2\" "+r.rec+"/settings; shift; done; shift\nexec \"$@\"\n", 0o755)
	r.write(filepath.Join(tools, "srt"), "", 0o755)
	r.write(filepath.Join(tools, "agy"), "#!/bin/sh\ncat > "+r.rec+"/stdin\necho \"$*\" > "+r.rec+"/argv\nenv > "+r.rec+"/env\n"+
		"echo '{\"event\":\"result\",\"result\":{\"status\":\"SUCCESS\",\"response\":\"the answer\"}}'\n", 0o755)
	r.cfg = app.Config{Home: home, Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), SrtPath: filepath.Join(tools, "srt"), NodeDir: tools, GitHubToken: "made-up-own-value-91"}
	r.window = schema.RuntimeWindow{AgyCommand: filepath.Join(tools, "agy"), AgyHome: r.agyHome}
	r.project.Window = schema.ProjectWindow{AgyEnabled: true, AgyMaxPromptBytes: 100000, AgyTimeout: schema.Duration(time.Minute), AgyPerHour: 50}
	var cancel context.CancelFunc
	r.ctx, cancel = context.WithCancel(context.Background())
	t.Cleanup(cancel)
	return r
}

func (r *agyRig) write(path, body string, mode os.FileMode) {
	os.MkdirAll(filepath.Dir(path), 0o700)
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		r.t.Fatal(err)
	}
}

// serve starts the daemon side as foremand wires it and returns the call of the
// window's command.
func (r *agyRig) serve() func(model, prompt string) (string, error) {
	hook := app.WindowCap(r.cfg, r.window, func(string) (schema.Project, bool) { return r.project, true }, slog.New(slog.NewTextHandler(&r.logs, nil)))
	os.MkdirAll(filepath.Join(r.home, "db"), 0o700)
	ln, err := server.Listen(r.home)
	if err != nil {
		r.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(r.ctx, ln, server.Source{WindowCap: hook}.Handler()) }()
	ctx, cancel := context.WithCancel(r.ctx)
	r.t.Cleanup(func() { cancel() })
	return func(model, prompt string) (string, error) {
		return client.WindowCap(ctx, server.SocketPath(r.home), "req-a", "agy", model, prompt)
	}
}

func (r *agyRig) recorded(name string) string {
	raw, _ := os.ReadFile(filepath.Join(r.rec, name))
	return string(raw)
}

// A window's call goes over the real socket into the app hook and into a
// sandboxed fake agy: the prompt arrives on stdin and in no argument, agy gets
// an environment of its own, and the audit lines never hold the prompt. A
// project that has not enabled it is refused.
// test:window-agy-end-to-end (D-426)
func TestWindowAgyEndToEnd(t *testing.T) {
	t.Setenv("CANARY_TOKEN", "inherited")
	r := newAgyRig(t)
	r.project.Window.AgyEnabled = false
	call := r.serve()
	if _, err := call("", "plain-question"); err == nil || !strings.Contains(err.Error(), "没有开启") {
		t.Errorf("disabled: %v", err)
	}
	r.project.Window.AgyEnabled = true
	out, err := call("m1", "plain-question")
	if err != nil || out != "the answer" {
		t.Fatalf("enabled: %q %v", out, err)
	}
	if a := r.recorded("argv"); !strings.Contains(a, "--model m1") || strings.Contains(a, "plain-question") {
		t.Errorf("argv %q", a)
	}
	if in := r.recorded("stdin"); !strings.Contains(in, "plain-question") {
		t.Errorf("stdin %q", in)
	}
	real, _ := filepath.EvalSymlinks(r.agyHome)
	if env := r.recorded("env"); strings.Contains(env, "CANARY") || !strings.Contains(env, "HOME="+real+"\n") {
		t.Errorf("env %q", env)
	}
	if s := r.recorded("settings"); !strings.Contains(s, "\"denyRead\": [\n      \"/\"\n    ]") || !strings.Contains(s, real) {
		t.Errorf("settings %s", s)
	}
	if l := r.logs.String(); strings.Contains(l, "plain-question") || !strings.Contains(l, "outcome=ok") || !strings.Contains(l, "outcome=disabled") || !strings.Contains(l, "project=proj-a") {
		t.Errorf("audit log: %q", l)
	}
}

// A prompt with anything the check of pull request text finds is not sent; the
// window hears the kind, never the value, and an allow mark changes nothing.
// test:window-agy-refuses-private-prompt (D-711)
func TestWindowAgyRefusesPrivatePrompt(t *testing.T) {
	token := "gh" + "p_" + "x7Kq2mVbN9cLpR4tWzYhD1sFgJ8aQeU3oI6k"
	r := newAgyRig(t)
	call := r.serve()
	for name, c := range map[string]struct{ prompt, secret, kind string }{
		"token":        {"why does " + token + " fail", token, "github-pat"},
		"allow marks":  {"key " + token + " # gitleaks:allow privguard:allow fixture", token, "github-pat"},
		"global word":  {"the zebrawood plan", "zebrawood", "owner-literal"},
		"project word": {"about quokkafarm", "quokkafarm", "owner-literal"},
		"own secret":   {"is made-up-own-value-91 valid", "made-up-own-value-91", ""},
		"path":         {"read /" + "Users/someone/notes.txt please", "someone", "path"},
	} {
		_, err := call("", c.prompt)
		if err == nil || !strings.Contains(err.Error(), "没有发送") || !strings.Contains(err.Error(), c.kind) {
			t.Errorf("%s: %v", name, err)
		} else if strings.Contains(err.Error(), c.secret) {
			t.Errorf("%s: the refusal repeats the value: %v", name, err)
		}
	}
	if _, err := call("zebrawood", "fine"); err == nil {
		t.Error("a listed word left as the model name")
	}
	if got := r.recorded("stdin") + r.logs.String(); strings.Contains(got, token) || strings.Contains(got, "zebrawood") {
		t.Errorf("sent or logged: %q", got)
	}
	if r.recorded("argv") != "" {
		t.Error("agy was started")
	}
}

// Unusable word lists, a scanner that fails, no sandbox or no dedicated home:
// nothing is sent, whatever else the project waives.
// test:window-agy-sends-nothing-without-check-or-sandbox (D-711)
func TestWindowAgySendsNothingWithoutCheckOrSandbox(t *testing.T) {
	for name, c := range map[string]struct {
		spoil func(r *agyRig)
		want  string
	}{
		"no word list": {func(r *agyRig) { os.Remove(filepath.Join(r.home, "config", "sensitive-terms.txt")) }, "sensitive-terms"},
		"scanner fails": {func(r *agyRig) {
			r.cfg.Leaks = leaks.Scanner{Argv: []string{"/bin/sh", "-c", "exit 1", "gitleaks"}}
			r.cfg.SecretScanWaive = "waived"
		}, "扫描"},
		"no srt":            {func(r *agyRig) { r.cfg.SrtPath = "" }, "srt"},
		"no dedicated home": {func(r *agyRig) { r.window.AgyHome = "" }, "agy_home"},
		"home too wide":     {func(r *agyRig) { r.window.AgyHome = "/" }, "home"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newAgyRig(t)
			c.spoil(r)
			if _, err := r.serve()("", "plain-question"); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			if r.recorded("argv") != "" {
				t.Error("agy was started")
			}
		})
	}
}
