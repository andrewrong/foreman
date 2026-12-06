package session

import (
	"context"
	"encoding/base64"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// recordingRunner fails every clone as a private repo does without a
// credential, after recording the invocation (and echoing the credential in
// stderr the way a careless git could).
func recordingRunner(t *testing.T, seen *[]git.Command) *git.Runner {
	t.Helper()
	r, err := git.New(git.Config{
		Home:  filepath.Join(t.TempDir(), "home"),
		Clock: clock.NewFake(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)),
		Exec: func(_ context.Context, c git.Command) (git.Result, error) {
			*seen = append(*seen, c)
			return git.Result{ExitCode: 128, Stderr: []byte("fatal: auth failed for " + fakeToken)}, nil
		},
	})
	mustErr(t, err)
	return r
}

// The first clone of a private https repo authenticates like a later fetch:
// the credential only in the clone process's environment, never in argv, and
// scrubbed from the error.
func TestCloneMirrorWithTokenAuthenticatesTheFirstClone(t *testing.T) {
	var seen []git.Command
	r := recordingRunner(t, &seen)
	dir := filepath.Join(t.TempDir(), "p", "repo.git")
	_, err := CloneMirrorWithToken(context.Background(), r, dir, "https://github.example/o/r.git", fakeToken)
	if err == nil || len(seen) != 1 {
		t.Fatalf("want one failing clone, got err=%v calls=%d", err, len(seen))
	}
	b64 := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + fakeToken))
	env := strings.Join(seen[0].Env, "\n") + "\n"
	for _, want := range []string{"GIT_CONFIG_KEY_0=credential.helper", "GIT_CONFIG_VALUE_0=\n",
		"GIT_CONFIG_KEY_1=http.https://github.example/.extraHeader", "GIT_CONFIG_VALUE_1=Authorization: Basic " + b64} {
		if !strings.Contains(env, want) {
			t.Errorf("clone env lacks %q", want)
		}
	}
	if argv := strings.Join(seen[0].Args, " "); strings.Contains(argv, fakeToken) || strings.Contains(argv, b64) {
		t.Errorf("token in clone argv: %s", argv)
	}
	if strings.Contains(err.Error(), fakeToken) {
		t.Errorf("token in error: %v", err)
	}
}

// Without a token the clone carries no credential (public repos, tests).
func TestCloneMirrorWithoutTokenCarriesNoCredential(t *testing.T) {
	var seen []git.Command
	r := recordingRunner(t, &seen)
	_, _ = CloneMirror(context.Background(), r, filepath.Join(t.TempDir(), "p", "repo.git"), "https://github.example/o/r.git")
	if len(seen) != 1 || strings.Contains(strings.Join(seen[0].Env, "\n"), "extraHeader") {
		t.Fatalf("unexpected credential env: %v", seen)
	}
}

// A successful clone with a token leaves the token out of the mirror's config,
// and the mirror keeps it for later fetches.
func TestCloneMirrorWithTokenKeepsTokenOutOfTheMirror(t *testing.T) {
	r := newRunner(t)
	ctx := context.Background()
	m, err := CloneMirrorWithToken(ctx, r, filepath.Join(t.TempDir(), "repo.git"), seedRemote(t, r), fakeToken)
	mustErr(t, err)
	cfg, err := r.Run(ctx, m.Dir, "config", "--list", "--local")
	mustErr(t, err)
	if strings.Contains(cfg, fakeToken) {
		t.Errorf("token stored in the mirror's config:\n%s", cfg)
	}
	if m.token != fakeToken {
		t.Error("the cloned mirror does not carry the fetch token")
	}
}
