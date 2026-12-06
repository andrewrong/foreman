package main

import (
	"bytes"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

const sourceToken = "tok-0123456789abcdef0123456789abcdef" // gitleaks:allow fake test value

const sourceOrigin = "https://github.com/acme/app.git"

// sourceWorld is a FOREMAN_HOME that holds only configuration and a github
// token (no daemon socket, no database), a local repository standing in for
// GitHub, and a stand-in `git` first on PATH that behaves like a private
// repository: a command that talks to the origin succeeds only when its
// environment carries the injected Authorization header. It logs every call
// (directory, argv, environment). leak makes the failure echo the credential
// like a chatty proxy.
type sourceWorld struct {
	t      *testing.T
	home   string
	remote string
	dir    string
	log    string
	leakF  string
}

func newSourceWorld(t *testing.T) *sourceWorld {
	t.Helper()
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	home := shortHome(t)
	secretsDir := filepath.Join(home, "secrets")
	if err := os.MkdirAll(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secretsDir, "foreman.github.token"), []byte(sourceToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, home, map[string]string{
		"runtime.toml":          strings.Replace(keeperRuntimeTOML, "/srv/s", secretsDir, 1),
		"roles.toml":            leakRolesTOML,
		"projects/foreman.toml": "repo_path = \"/srv/foreman\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n",
	})
	w := &sourceWorld{t: t, home: home, remote: filepath.Join(home, "fake-github"), dir: filepath.Join(home, "keeper", "build", "acme", "app"),
		log: filepath.Join(home, "calls.log"), leakF: filepath.Join(home, "leak.flag")}
	for _, a := range [][]string{{"init", "-q", "-b", "main"}, {"commit", "-q", "--allow-empty", "-m", "one"}} {
		sourceGit(t, w.remote, a...)
	}
	shimDir := filepath.Join(home, "shim")
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	header := w.header()
	script := "#!/bin/sh\n" +
		"{ echo \"@@ $(pwd -P)\"; for a in \"$@\"; do echo \"A $a\"; done; env | sort | sed 's/^/E /'; } >> '" + w.log + "'\n" +
		"case \" $* \" in *\" clone \"*|*\" fetch \"*|*\" set-head \"*)\n" +
		"  if [ \"$GIT_CONFIG_VALUE_1\" != '" + header + "' ]; then\n" +
		"    echo \"fatal: could not read Username for 'https://github.com': terminal prompts disabled\" >&2; exit 128; fi\n" +
		"  if [ -e '" + w.leakF + "' ]; then\n" +
		"    echo 'fatal: unable to access " + sourceOrigin + ": rejected " + header + " token " + sourceToken + "' >&2; exit 128; fi;;\n" +
		"esac\n" +
		"n=$#; i=0\n" +
		"while [ $i -lt $n ]; do a=$1; shift; [ \"$a\" = '" + sourceOrigin + "' ] && a='" + w.remote + "'; set -- \"$@\" \"$a\"; i=$((i+1)); done\n" +
		"exec " + realGit + " \"$@\"\n"
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FOREMAN_HOME", home)
	return w
}

func sourceGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (w *sourceWorld) header() string {
	return "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+sourceToken))
}

// calls parses the stand-in's log into one git.Command per invocation.
func (w *sourceWorld) calls() []git.Command {
	b, _ := os.ReadFile(w.log)
	var out []git.Command
	for _, line := range strings.Split(string(b), "\n") {
		switch {
		case strings.HasPrefix(line, "@@ "):
			out = append(out, git.Command{Dir: strings.TrimPrefix(line, "@@ ")})
		case strings.HasPrefix(line, "A ") && len(out) > 0:
			out[len(out)-1].Args = append(out[len(out)-1].Args, strings.TrimPrefix(line, "A "))
		case strings.HasPrefix(line, "E ") && len(out) > 0:
			out[len(out)-1].Env = append(out[len(out)-1].Env, strings.TrimPrefix(line, "E "))
		}
	}
	// The test's own sourceGit calls pass through the stand-in too; they are
	// not the command under test.
	return slices.DeleteFunc(out, func(c git.Command) bool { return slices.Contains(c.Args, "user.email=t@example.invalid") })
}

func (w *sourceWorld) leak() {
	if err := os.WriteFile(w.leakF, nil, 0o600); err != nil {
		w.t.Fatal(err)
	}
}

func (w *sourceWorld) fetch(extra ...string) (int, string, string) {
	var out, errb bytes.Buffer
	args := append([]string{"source", "fetch", "acme/app", "--dir", w.dir}, extra...)
	code := run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// test:source-fetch-authenticates-clone-and-fetch (D-332): the first call
// clones, the next fetches; both reach git with the credential environment
// (credential helper cleared, extraHeader scoped to github.com) and with no
// token in argv, and the work lands in the directory that was passed.
func TestSourceFetchAuthenticatesCloneAndFetch(t *testing.T) {
	w := newSourceWorld(t)
	if code, _, errb := w.fetch(); code != 0 {
		t.Fatalf("first fetch (clone): exit %d: %s", code, errb)
	}
	sourceGit(t, w.remote, "commit", "-q", "--allow-empty", "-m", "two")
	want := sourceGit(t, w.remote, "rev-parse", "HEAD")
	if code, _, errb := w.fetch(); code != 0 {
		t.Fatalf("second fetch: exit %d: %s", code, errb)
	}
	if got := sourceGit(t, w.dir, "rev-parse", "origin/main"); got != want {
		t.Errorf("origin/main = %s after the fetch; want %s", got, want)
	}
	var clones, fetches int
	for _, c := range w.calls() {
		isClone, isFetch := slices.Contains(c.Args, "clone"), slices.Contains(c.Args, "fetch")
		if !isClone && !isFetch {
			continue
		}
		if isClone {
			clones++
		} else {
			fetches++
		}
		env := strings.Join(c.Env, "\n") + "\n"
		for _, need := range []string{"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=\n",
			"GIT_CONFIG_KEY_1=http.https://github.com/.extraHeader", "GIT_CONFIG_VALUE_1=" + w.header(), "GIT_CONFIG_GLOBAL=/dev/null"} {
			if !strings.Contains(env, need) {
				t.Errorf("%v lacks %q in its environment", c.Args, need)
			}
		}
		if strings.Contains(strings.Join(c.Args, " "), sourceToken) {
			t.Errorf("token in argv: %v", c.Args)
		}
	}
	if clones != 1 || fetches < 2 {
		t.Errorf("want 1 clone and a fetch per call, got %d clones %d fetches", clones, fetches)
	}
}

// test:source-fetch-needs-no-daemon (D-332): there is no foremand, no socket
// and no database under the home; the command still fetches, and it leaves
// the project mirrors and everything else of the home alone.
func TestSourceFetchNeedsNoDaemon(t *testing.T) {
	w := newSourceWorld(t)
	mirror := filepath.Join(w.home, "projects", "foreman", "repo.git")
	sourceGit(t, mirror, "init", "-q", "--bare")
	before := sourceGit(t, mirror, "count-objects", "-v")
	if code, _, errb := w.fetch(); code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	if _, err := os.Stat(filepath.Join(w.home, "run")); err == nil {
		t.Error("the command created run/ (daemon state) under the home")
	}
	if got := sourceGit(t, mirror, "count-objects", "-v"); got != before {
		t.Errorf("project mirror changed:\n%s\n->\n%s", before, got)
	}
	realDir, err := filepath.EvalSymlinks(w.dir)
	if err != nil {
		t.Fatal(err)
	}
	realParent := filepath.Dir(realDir)
	for _, c := range w.calls() {
		if c.Dir != realDir && c.Dir != realParent {
			t.Errorf("git ran in %s, outside the directory it was given: %v", c.Dir, c.Args)
		}
		if slices.Contains(c.Args, mirror) {
			t.Errorf("git touched the mirror: %v", c.Args)
		}
	}
}

// test:source-fetch-leaks-no-token (D-332): neither the output, the error of a
// rejected fetch nor the checkout's .git/config ever holds the token or its
// Basic payload, and a failure exits non-zero.
func TestSourceFetchLeaksNoToken(t *testing.T) {
	w := newSourceWorld(t)
	code, out, errb := w.fetch()
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + sourceToken))
	cfg := sourceGit(t, w.dir, "config", "--local", "--list")
	for name, text := range map[string]string{"stdout": out, "stderr": errb, ".git/config": cfg} {
		if strings.Contains(text, sourceToken) || strings.Contains(text, b64) || strings.Contains(strings.ToLower(text), "extraheader") {
			t.Errorf("%s holds the credential:\n%s", name, text)
		}
	}
	w.leak()
	code, out, errb = w.fetch()
	if code == 0 {
		t.Fatal("a rejected fetch exited 0")
	}
	for name, text := range map[string]string{"stdout": out, "stderr": errb} {
		if strings.Contains(text, sourceToken) || strings.Contains(text, b64) {
			t.Errorf("%s of the failure leaks the credential:\n%s", name, text)
		}
	}
	if !strings.Contains(errb, "rejected") {
		t.Errorf("the failure lost its reason: %q", errb)
	}
}

// A missing token is a plain failure that runs no git at all, not a prompt.
func TestSourceFetchWithoutTokenFails(t *testing.T) {
	w := newSourceWorld(t)
	if err := os.Remove(filepath.Join(w.home, "secrets", "foreman.github.token")); err != nil {
		t.Fatal(err)
	}
	code, _, errb := w.fetch()
	if n := len(w.calls()); code == 0 || n != 0 {
		t.Fatalf("exit %d with %d git calls; want a failure before any git call (%s)", code, n, errb)
	}
}

func TestSourceFetchUsage(t *testing.T) {
	var out, errb bytes.Buffer
	for _, args := range [][]string{{"source"}, {"source", "fetch"}, {"source", "fetch", "acme/app"}, {"source", "fetch", "bad", "--dir", "/x"}} {
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: exit %d; want 2", args, code)
		}
	}
}
