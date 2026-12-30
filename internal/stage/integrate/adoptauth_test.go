package integrate

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"

	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const (
	adoptToken    = "tok-0123456789abcdef" // gitleaks:allow fake test value
	privateOrigin = "https://github.example/o/r.git"
)

// privateOriginServe stands in for a private GitHub repo at the exec layer: any
// fetch, push or ls-remote of "origin" succeeds (served from the local remote)
// only when the command carries the credential environment (extraHeader for the
// host, credential.helper cleared); otherwise git's prompt-less failure is
// returned. leak makes the adopt fetch fail echoing the credential like a
// chatty proxy.
type privateOriginServe struct {
	mu         sync.Mutex
	remote     string
	leak       bool
	unauthed   []string // origin commands that lacked the credential
	adoptFetch int      // authenticated fetches into the adopt namespace
}

func (p *privateOriginServe) serve(c wsgit.Command) (wsgit.Result, bool) {
	i := slices.Index(c.Args, "origin")
	if i < 0 || !slices.ContainsFunc(c.Args, func(a string) bool { return a == "fetch" || a == "push" || a == "ls-remote" }) {
		return wsgit.Result{}, false
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + adoptToken))
	p.mu.Lock()
	defer p.mu.Unlock()
	ok := slices.Contains(c.Env, "GIT_CONFIG_VALUE_1=Authorization: Basic "+b64) &&
		slices.Contains(c.Env, "GIT_CONFIG_KEY_1=http.https://github.example/.extraHeader") &&
		slices.Contains(c.Env, "GIT_CONFIG_KEY_0=credential.helper") && slices.Contains(c.Env, "GIT_CONFIG_VALUE_0=")
	if !ok {
		p.unauthed = append(p.unauthed, strings.Join(c.Args, " "))
		return wsgit.Result{ExitCode: 128, Stderr: []byte("fatal: could not read Username for 'https://github.example': terminal prompts disabled\n")}, true
	}
	if slices.Contains(c.Args, "fetch") && slices.ContainsFunc(c.Args, func(a string) bool { return strings.Contains(a, "refs/foreman/remote/") }) {
		p.adoptFetch++
		if p.leak {
			return wsgit.Result{ExitCode: 128, Stderr: []byte("fatal: unable to access " + privateOrigin + ": rejected Authorization: Basic " + b64 + " token " + adoptToken + "\n")}, true
		}
	}
	c.Args = slices.Clone(c.Args)
	c.Args[i] = p.remote
	res, _ := wsgit.OSExec(context.Background(), c)
	return res, true
}

// pushedPrivateWorld publishes once (origin is the local path), then makes the
// origin a private https one and GitHub's copy of the branch move on.
func pushedPrivateWorld(t *testing.T, leak bool) (*world, *privateOriginServe, string) {
	t.Helper()
	ctx := context.Background()
	w := newWorld(t)
	if res, err := Run(ctx, w.env, w.req(false, 0)); err != nil || res.PR != 7 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	other := w.otherCheckout()
	w.in(other, []string{"commit", "-q", "--allow-empty", "-m", "update-branch (github)"}, []string{"push", "-q", "origin", "HEAD:refs/heads/foreman/r1"})
	remoteTip, _ := w.git.Line(ctx, w.remote, "rev-parse", "refs/heads/foreman/r1")
	w.in(w.integ.Path, []string{"config", "remote.origin.url", privateOrigin})
	if err := w.integ.UseToken(adoptToken); err != nil {
		t.Fatal(err)
	}
	p := &privateOriginServe{remote: w.remote, leak: leak}
	w.fetches.mu.Lock()
	w.fetches.serve = p.serve
	w.fetches.mu.Unlock()
	return w, p, remoteTip
}

// test:publish-adopt-authenticates-the-fetch (D-333): the adopt the publish
// makes before its base merge reaches git with the push credential. A private
// origin rejects it otherwise (the R-7 incident), and the stage would go on
// with a stale local branch.
func TestPublishAdoptAuthenticatesTheFetch(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, p, remoteTip := pushedPrivateWorld(t, false)
	res, err := Run(ctx, w.env, w.req(false, 7))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.unauthed) > 0 {
		t.Errorf("origin commands without the credential: %v", p.unauthed)
	}
	if p.adoptFetch == 0 {
		t.Fatal("no authenticated adopt fetch reached the private origin")
	}
	if local, _ := w.integ.BranchSHA(ctx, "r1"); local != remoteTip || res.Head != remoteTip {
		t.Errorf("local %s, result head %s; want the remote tip %s (the authenticated adopt did not land)", local, res.Head, remoteTip)
	}
}

// test:publish-adopt-error-does-not-leak-token (D-333): a failing adopt fetch
// whose git stderr carries the credential reaches neither the log nor the
// result or hand-off text of the stage.
func TestPublishAdoptErrorDoesNotLeakToken(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w, p, _ := pushedPrivateWorld(t, true)
	var logs bytes.Buffer
	env := w.env
	env.Log = slog.New(slog.NewTextHandler(&logs, nil))
	res, err := Run(ctx, env, w.req(false, 7))
	if p.adoptFetch == 0 {
		t.Fatal("no adopt fetch reached the private origin")
	}
	if !strings.Contains(logs.String(), "adopt the remote requirement branch failed") {
		t.Fatalf("the failed adopt was not logged: %q", logs.String())
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + adoptToken))
	all := logs.String() + fmt.Sprintf("%+v|%v", res, err)
	if strings.Contains(all, adoptToken) || strings.Contains(all, b64) {
		t.Errorf("the credential leaked:\n%s", all)
	}
}
