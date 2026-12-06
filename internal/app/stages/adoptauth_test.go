package stages

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/integrate"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

const (
	adoptToken    = "tok-0123456789abcdef" // gitleaks:allow fake test value
	privateOrigin = "https://github.example/o/r.git"
)

// privateHost is the exec layer of a private GitHub repo: a command that talks
// to "origin" is answered from the local remote only when it carries the
// credential environment (extraHeader for the host, credential.helper cleared).
// Every command that reaches git after it is recorded.
type privateHost struct {
	mu       sync.Mutex
	remote   string
	leak     bool
	on       bool
	origin   []string // commands that talk to origin, with whether they were authenticated
	unauthed []string
	creds    []string // commands other than the adopt fetch that carried a credential
	network  []string // commands, other than the adopt fetch, that touch origin or an https URL
}

func (p *privateHost) exec(ctx context.Context, c git.Command) (git.Result, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.on {
		return git.OSExec(ctx, c)
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + adoptToken))
	authed := slices.Contains(c.Env, "GIT_CONFIG_VALUE_1=Authorization: Basic "+b64) &&
		slices.Contains(c.Env, "GIT_CONFIG_KEY_1=http.https://github.example/.extraHeader") &&
		slices.Contains(c.Env, "GIT_CONFIG_KEY_0=credential.helper") && slices.Contains(c.Env, "GIT_CONFIG_VALUE_0=")
	i := slices.Index(c.Args, "origin")
	isAdopt := i >= 0 && slices.Contains(c.Args, "fetch") && slices.ContainsFunc(c.Args, func(a string) bool { return strings.Contains(a, "refs/foreman/remote/") })
	if !isAdopt {
		if i >= 0 || slices.ContainsFunc(c.Args, func(a string) bool { return strings.HasPrefix(a, "https://") }) {
			p.network = append(p.network, strings.Join(c.Args, " "))
		}
		if slices.ContainsFunc(c.Env, func(e string) bool { return strings.Contains(e, "extraHeader") }) {
			p.creds = append(p.creds, strings.Join(c.Args, " "))
		}
		return git.OSExec(ctx, c)
	}
	p.origin = append(p.origin, strings.Join(c.Args, " "))
	if !authed {
		p.unauthed = append(p.unauthed, strings.Join(c.Args, " "))
		return git.Result{ExitCode: 128, Stderr: []byte("fatal: could not read Username for 'https://github.example': terminal prompts disabled\n")}, nil
	}
	if p.leak {
		return git.Result{ExitCode: 128, Stderr: []byte("fatal: unable to access " + privateOrigin + ": rejected Authorization: Basic " + b64 + " token " + adoptToken + "\n")}, nil
	}
	c.Args = slices.Clone(c.Args)
	c.Args[i] = p.remote
	return git.OSExec(ctx, c)
}

// adoptWorld is a workspace whose requirement branch on a private origin is one
// commit ahead of foreman's copy; it returns the workspace, the session repo
// and the remote tip.
func adoptWorld(t *testing.T, leak bool) (Workspace, *privateHost, string, string) {
	t.Helper()
	ctx := context.Background()
	p := &privateHost{leak: leak}
	r, err := git.New(git.Config{Home: filepath.Join(t.TempDir(), "home"), Exec: p.exec,
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Ident: &git.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	run := func(dir string, args ...string) {
		t.Helper()
		if _, err := r.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	remote, work := filepath.Join(root, "remote.git"), filepath.Join(root, "work")
	p.remote = remote
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	run("", "init", "--bare", "-b", "main", remote)
	run(work, "init", "-b", "main")
	commit := func(file, ref string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(work, file), []byte(file), 0o600); err != nil {
			t.Fatal(err)
		}
		run(work, "add", "-A")
		run(work, "commit", "-m", file)
		run(work, "push", remote, "HEAD:refs/heads/"+ref)
	}
	commit("seed.txt", "main")
	m, err := session.CloneMirror(ctx, r, session.MirrorDir(r.Home(), "p"), remote)
	if err != nil {
		t.Fatal(err)
	}
	integ, err := integrate.Init(ctx, r, m, filepath.Join(t.TempDir(), "integ"), git.Identity{Name: "foreman", Email: "foreman@users.noreply.example"})
	if err != nil {
		t.Fatal(err)
	}
	ident := git.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"}
	const branch = "foreman/r1"
	tip, _ := r.Line(ctx, work, "rev-parse", "HEAD")
	run(integ.Path, "branch", branch, tip)
	run(work, "push", remote, "HEAD:refs/heads/"+branch) // the branch was pushed before
	if err := m.ImportBranch(ctx, integ.Path, branch); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "sess")
	if _, err := session.Create(ctx, r, m, dir, session.Spec{ReqID: "r1", BaseBranch: branch, Identity: ident}); err != nil {
		t.Fatal(err)
	}
	run(work, "checkout", "-b", branch)
	commit("from-github.txt", branch) // GitHub's update-branch
	want, _ := r.Line(ctx, work, "rev-parse", "HEAD")

	run(integ.Path, "config", "remote.origin.url", privateOrigin)
	if err := integ.UseToken(adoptToken); err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	p.on = true
	p.mu.Unlock()
	return Workspace{Git: r, Mirror: m, Integ: integ, Ident: ident}, p, dir, want
}

// test:workspace-adopt-remote-authenticates-the-fetch (D-333): the coder-round
// adopt reaches a private origin with the push credential, and the session repo
// refresh that follows reads only local repositories: no network git runs
// there and no credential reaches those commands.
func TestWorkspaceAdoptRemoteAuthenticatesTheFetch(t *testing.T) {
	ctx := context.Background()
	w, p, dir, want := adoptWorld(t, false)
	if err := w.AdoptRemote(ctx, "r1", dir, "foreman/r1"); err != nil {
		t.Fatal(err)
	}
	got, _ := w.Git.Line(ctx, dir, "rev-parse", "HEAD")
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.origin) != 1 || len(p.unauthed) > 0 {
		t.Fatalf("origin fetches %v, without the credential %v; want exactly one, authenticated", p.origin, p.unauthed)
	}
	if got != want {
		t.Errorf("session repo HEAD %s; want the remote tip %s", got, want)
	}
	if len(p.network) > 0 {
		t.Errorf("the session repo refresh used the network: %v", p.network)
	}
	if len(p.creds) > 0 {
		t.Errorf("the credential reached other git commands: %v", p.creds)
	}
}

// test:workspace-adopt-remote-error-does-not-leak-token (D-333): the error the
// coder round logs when the adopt fetch fails (git stderr echoing the
// credential) carries no token.
func TestWorkspaceAdoptRemoteErrorDoesNotLeakToken(t *testing.T) {
	w, p, dir, _ := adoptWorld(t, true)
	err := w.AdoptRemote(context.Background(), "r1", dir, "foreman/r1")
	if err == nil {
		t.Fatal("a fetch the host rejected succeeded")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + adoptToken))
	if s := err.Error(); strings.Contains(s, adoptToken) || strings.Contains(s, b64) {
		t.Errorf("error leaks the credential: %v", err)
	}
	if len(p.origin) != 1 {
		t.Errorf("origin fetches %v; want the one adopt fetch", p.origin)
	}
}
