package integrate

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/workspace/git"
)

const privateOrigin = "https://github.example/o/r.git"

// privateHost stands in for a private GitHub repo: a fetch of "origin"
// succeeds (served from the local remote) only when the command carries the
// injected Authorization header; otherwise git's own prompt-less failure is
// returned. leak makes the failure echo the credential like a chatty proxy.
func privateHost(w *world, leak bool) func(git.Command) (git.Result, bool) {
	want := "Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+fakeToken))
	return func(c git.Command) (git.Result, bool) {
		i := slices.Index(c.Args, "origin")
		if i < 0 || !slices.Contains(c.Args, "fetch") {
			return git.Result{}, false
		}
		if !slices.Contains(c.Env, "GIT_CONFIG_VALUE_1="+want) {
			return git.Result{ExitCode: 128, Stderr: []byte("fatal: could not read Username for 'https://github.example': terminal prompts disabled\n")}, true
		}
		if leak {
			return git.Result{ExitCode: 128, Stderr: []byte("fatal: unable to access " + privateOrigin + ": rejected " + want + " token " + fakeToken + "\n")}, true
		}
		c.Args = slices.Clone(c.Args)
		c.Args[i] = w.remote
		res, _ := git.OSExec(context.Background(), c)
		return res, true
	}
}

func privateWorld(t *testing.T, leak bool) *world {
	t.Helper()
	ctx := context.Background()
	w := newWorld(t, "main")
	readyToPush(t, w)
	mustErr(t, w.integ.Push(ctx, "r1")) // while origin is still the local path
	must(w.r.Run(ctx, w.integ.Path, "config", "remote.origin.url", privateOrigin))
	mustErr(t, w.integ.UseToken(fakeToken))
	w.rec.mu.Lock()
	w.rec.serve = privateHost(w, leak)
	w.rec.mu.Unlock()
	return w
}

// A private origin rejects unauthenticated fetches: AdoptRemote must carry the
// push credential, or merge-stage syncLocal fails forever after update-branch.
func TestAdoptRemoteAuthenticatesTheFetch(t *testing.T) {
	ctx := context.Background()
	w := privateWorld(t, false)
	other := w.otherClone()
	must(w.r.Run(ctx, other, "checkout", "--quiet", "-B", "foreman/r1", "origin/foreman/r1"))
	writeFiles(t, other, map[string]string{"upd.txt": "u\n"})
	must(w.r.Run(ctx, other, "add", "-A"))
	must(w.r.Run(ctx, other, "commit", "-q", "-m", "update-branch"))
	want := strings.TrimSpace(must(w.r.Line(ctx, other, "rev-parse", "HEAD")))
	must(w.r.Run(ctx, other, "push", "-q", "origin", "HEAD:refs/heads/foreman/r1"))

	tip, err := w.integ.AdoptRemote(ctx, "r1")
	if err != nil {
		t.Fatal(err)
	}
	if tip != want || w.integLine("rev-parse", "refs/heads/foreman/r1") != want {
		t.Errorf("tip %s, local %s; want %s", tip, w.integLine("rev-parse", "refs/heads/foreman/r1"), want)
	}
	if got := w.integLine("rev-parse", remoteRefPrefix+"foreman/r1"); got != want {
		t.Errorf("fetched ref %s; want %s", got, want)
	}
	cfg := must(w.r.Run(ctx, w.integ.Path, "config", "--local", "--list"))
	if strings.Contains(cfg, fakeToken) || strings.Contains(cfg, "extraheader") {
		t.Errorf("credential reached the config file:\n%s", cfg)
	}
}

// A failing authenticated fetch never puts the token into the error.
func TestAdoptRemoteErrorDoesNotLeakToken(t *testing.T) {
	w := privateWorld(t, true)
	_, err := w.integ.AdoptRemote(context.Background(), "r1")
	if err == nil {
		t.Fatal("fetch rejected by the host succeeded")
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + fakeToken))
	if s := err.Error(); strings.Contains(s, fakeToken) || strings.Contains(s, b64) {
		t.Errorf("error leaks the credential: %v", err)
	}
}
