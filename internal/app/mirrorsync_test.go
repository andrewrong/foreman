package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// A project whose mirror is not cloned yet gets its first clone with the same
// GitHub credential later fetches use; the daemon used to die on a private repo
// with "terminal prompts disabled" because the token was injected after the clone.
func TestFirstMirrorCloneUsesGitHubToken(t *testing.T) {
	t.Parallel()
	const token = "tok-0123456789abcdef" // gitleaks:allow fake test value
	var seen []wsgit.Command
	g, err := wsgit.New(wsgit.Config{
		Home: filepath.Join(t.TempDir(), "githome"),
		Exec: func(_ context.Context, c wsgit.Command) (wsgit.Result, error) {
			seen = append(seen, c)
			return wsgit.Result{ExitCode: 128, Stderr: []byte("fatal: could not read Username for 'https://github.example': terminal prompts disabled")}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	a := &App{Git: g}
	cfg := Config{Home: t.TempDir(), Project: "p", Remote: "https://github.example/o/r.git", GitHubToken: token}
	if _, _, err := a.wireProject(context.Background(), cfg, shared{}); err == nil {
		t.Fatal("clone should have failed")
	}
	if len(seen) != 1 || !strings.Contains(strings.Join(seen[0].Env, "\n"), "http.https://github.example/.extraHeader") {
		t.Fatalf("first clone carried no GitHub credential: %v", seen)
	}
	if strings.Contains(strings.Join(seen[0].Args, " "), token) {
		t.Error("token in argv")
	}
}

// The loop's own call (tickMirrors, what Serve runs each round) brings an
// idle project's mirror up to the owner's push after ten minutes, in the
// background, and Wait lets the daemon end with nothing left running.
func TestIdleMirrorRefreshRunsFromTheLoop(t *testing.T) {
	t.Parallel()
	ctx, r := context.Background(), newRemoteRig(t, nil)
	m, clk := r.m, r.clk
	a := &App{Projects: []*Project{{ProjectID: "demo", Mirror: m}}}
	a.tickMirrors(ctx, clk, t.Logf)
	want := r.push("owner push")
	clk.Advance(session.RefreshEvery)
	a.tickMirrors(ctx, clk, t.Logf)
	a.waitMirrors()
	if got, err := m.BranchSHA(ctx, "main"); err != nil || got != want {
		t.Fatalf("idle mirror head = %q (%v), want %s", got, err, want)
	}
}
