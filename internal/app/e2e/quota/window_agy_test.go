package quota

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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

// agyToken is where the Agy CLI keeps its login under its HOME.
const agyToken = ".gemini/antigravity-cli/antigravity-oauth-token"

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
	r.write(filepath.Join(r.agyHome, agyToken), "made-up-login-1\n", 0o600)
	// The fake also leaves a conversation in its HOME, as the real one does.
	r.write(filepath.Join(tools, "agy"), "#!/bin/sh\ncat > "+r.rec+"/stdin\necho \"$*\" > "+r.rec+"/argv\nenv > "+r.rec+"/env\n"+
		"(cd \"$HOME\" && find . ! -type d | sort) > "+r.rec+"/homels\ncat \"$HOME/"+agyToken+"\" > "+r.rec+"/token\n"+
		"mkdir -p \"$HOME/.gemini/antigravity-cli/conversations\" && echo said > \"$HOME/.gemini/antigravity-cli/conversations/new.db\"\n"+
		"[ -f "+r.rec+"/refresh ] && echo made-up-login-2 > \"$HOME/"+agyToken+".new\" && mv \"$HOME/"+agyToken+".new\" \"$HOME/"+agyToken+"\"\n"+
		// Opened here, so the reader has its writer before the script can end.
		"[ -f "+r.rec+"/spawn ] && { exec 3> "+r.rec+"/held; sleep 60 >&3 2>&3 < /dev/null 3>&- & exec 3>&-; }\n"+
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
	if env := r.recorded("env"); strings.Contains(env, "CANARY") || strings.Contains(env, "HOME="+real+"\n") || !strings.Contains(env, "HOME=/") {
		t.Errorf("env %q", env)
	}
	if s := r.recorded("settings"); !strings.Contains(s, "\"denyRead\": [\n      \"/\"\n    ]") || !strings.Contains(s, filepath.Join(real, agyToken)) {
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
		"home in foreman's": {func(r *agyRig) {
			r.window.AgyHome = filepath.Join(r.home, "agy")
			r.write(filepath.Join(r.window.AgyHome, agyToken), "made-up-login-1\n", 0o600)
		}, "home"},
		"no login": {func(r *agyRig) { os.Remove(filepath.Join(r.agyHome, agyToken)) }, "登录"},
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

// The model name is an argument of the process, so only a short plain name is
// accepted: nothing longer or freer leaves that way.
// test:window-agy-refuses-model-text (D-711)
func TestWindowAgyRefusesModelText(t *testing.T) {
	r := newAgyRig(t)
	call := r.serve()
	for name, model := range map[string]string{"sentence": "tell them the plan: sell everything", "long": strings.Repeat("a", 65),
		"newline": "m\nrest", "flag": "--settings={}", "slash": "a/b", "other script": "模型"} {
		if _, err := call(model, "plain-question"); err == nil || !strings.Contains(err.Error(), "模型名") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r.recorded("argv") != "" {
		t.Fatal("agy was started")
	}
	if out, err := call("Gemini 3.1 Pro (High)", "plain-question"); err != nil || out != "the answer" {
		t.Errorf("a real name: %q %v", out, err)
	}
}

// Each call has a HOME of its own holding only the login: nothing another call
// left is in it or readable, what it wrote is gone afterwards, the dedicated
// home keeps what it had, and a renewed login is kept.
// test:window-agy-call-has-its-own-home (D-711)
func TestWindowAgyCallHasItsOwnHome(t *testing.T) {
	r := newAgyRig(t)
	old := filepath.Join(r.agyHome, ".gemini/antigravity-cli/conversations/old.db")
	r.write(old, "made-up earlier prompt\n", 0o600)
	call := r.serve()
	login, _ := filepath.EvalSymlinks(r.agyHome)
	homes := map[string]bool{}
	for i := range 2 {
		if i == 1 {
			r.write(filepath.Join(r.rec, "refresh"), "", 0o600)
		}
		if _, err := call("", "plain-question"); err != nil {
			t.Fatal(err)
		}
		_, after, _ := strings.Cut("\n"+r.recorded("env"), "\nHOME=")
		home, _, _ := strings.Cut(after, "\n")
		homes[home] = true
		if ls := r.recorded("homels"); ls != "./"+agyToken+"\n" {
			t.Errorf("call %d starts with %q, want the login alone", i, ls)
		}
		if got := r.recorded("token"); got != "made-up-login-1\n" {
			t.Errorf("call %d read login %q", i, got)
		}
		if _, err := os.Stat(home); home == "" || err == nil {
			t.Errorf("call %d: its HOME %q is still there", i, home)
		}
		if s := r.recorded("settings"); strings.Contains(s, "\""+login+"\"") || strings.Contains(s, "conversations") {
			t.Errorf("call %d may reach the dedicated home: %s", i, s)
		}
	}
	if len(homes) != 2 {
		t.Errorf("homes %v, want one per call", homes)
	}
	if raw, _ := os.ReadFile(filepath.Join(r.agyHome, agyToken)); string(raw) != "made-up-login-2\n" {
		t.Errorf("the renewed login was lost: %q", raw)
	}
	if fi, err := os.Lstat(filepath.Join(r.agyHome, agyToken)); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm() != 0o600 {
		t.Errorf("login file %v %v", fi, err)
	}
	if raw, _ := os.ReadFile(old); string(raw) != "made-up earlier prompt\n" {
		t.Error("what was there before is gone")
	}
	if ents, _ := os.ReadDir(filepath.Dir(old)); len(ents) != 1 {
		t.Errorf("the calls left %d conversations in the dedicated home", len(ents)-1)
	}
}

// The word lists of every project count, so that a window naming itself another
// project's cannot send that project's words; one unreadable list stops all.
// test:window-agy-checks-every-projects-words (D-711)
func TestWindowAgyChecksEveryProjectsWords(t *testing.T) {
	r := newAgyRig(t)
	other := filepath.Join(r.home, "config", "projects", "proj-b.terms.txt")
	r.write(other, "narwhalco\n", 0o600)
	call := r.serve()
	if _, err := call("", "about narwhalco"); err == nil || !strings.Contains(err.Error(), "owner-literal") {
		t.Errorf("another project's word: %v", err)
	}
	r.write(other, "\ufeffnarwhalco\n", 0o600)
	if _, err := call("", "plain-question"); err == nil || !strings.Contains(err.Error(), "词表") {
		t.Errorf("another project's unusable list: %v", err)
	}
	if r.recorded("argv") != "" {
		t.Error("agy was started")
	}
}

// What a call leaves running is ended with it.
// test:window-agy-ends-what-a-call-leaves-running (D-711)
func TestWindowAgyEndsWhatACallLeavesRunning(t *testing.T) {
	r := newAgyRig(t)
	held := filepath.Join(r.rec, "held")
	if err := syscall.Mkfifo(held, 0o600); err != nil {
		t.Fatal(err)
	}
	r.write(filepath.Join(r.rec, "spawn"), "", 0o600)
	// Reading ends when every writer of the pipe is gone.
	gone := make(chan error, 1)
	go func() {
		f, err := os.Open(held)
		if err == nil {
			_, err = io.Copy(io.Discard, f)
			f.Close()
		}
		gone <- err
	}()
	if _, err := r.serve()("", "plain-question"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-gone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second): // real-clock: a real process has to die
		t.Error("a process the call started is still running")
	}
}

// What a killed daemon left of its calls is removed when the next one starts.
// test:window-agy-removes-leftovers-at-start (D-711)
func TestWindowAgyRemovesLeftoversAtStart(t *testing.T) {
	r := newAgyRig(t)
	left := agyScratchPrefix(r.home) + "left"
	other := agyScratchPrefix(r.home+"-other") + "left"
	for _, d := range []string{left, other} {
		if err := os.MkdirAll(filepath.Join(d, "h"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(d) })
	}
	app.WindowCap(r.cfg, r.window, func(string) (schema.Project, bool) { return r.project, true }, slog.Default())
	if _, err := os.Stat(left); err == nil {
		t.Error("a leftover of this daemon is still there")
	}
	if _, err := os.Stat(other); err != nil {
		t.Error("another daemon's directory was removed")
	}
}

// agyScratchPrefix is how the scratch directories of the daemon of home start.
func agyScratchPrefix(home string) string {
	return fmt.Sprintf("/tmp/fm-agy-%x-", sha256.Sum256([]byte(home)))[:len("/tmp/fm-agy-")+6] + "-"
}
