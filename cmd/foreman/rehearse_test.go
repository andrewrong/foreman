package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/recover"
	"github.com/andrewrong/foreman/internal/store/sqlite"
)

// test:onboard-rehearse-command-end-to-end (D-425): `foreman onboard rehearse`
// reaches the daemon route, runs the rehearsal over a real repository, prints
// the Chinese conclusion first and records the outcome S7 reads.
func TestOnboardRehearseCommandEndToEnd(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "fmt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	t.Setenv("FOREMAN_HOME", home)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	repo := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"-c", "user.name=t", "-c", "user.email=t@example.invalid", "commit", "-q", "-m", "init"}} {
		c := exec.Command("git", args...)
		c.Dir = repo
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	clk := clock.NewFake(time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC))
	stores, err := sqlite.Open(context.Background(), filepath.Join(t.TempDir(), "db"), clk)
	if err != nil {
		t.Fatal(err)
	}
	defer stores.Close()
	ob := &recover.Onboarding{DB: stores.Global, Clock: clk}

	l0 := "false"
	inputs := func(_ context.Context, project string) (rehearse.Inputs, error) {
		return rehearse.Inputs{
			Project: project, Repo: repo, Branch: "main", Environ: os.Environ(),
			Prepare: func(context.Context) rehearse.Step {
				return rehearse.Step{Stage: rehearse.StagePrepare, Name: "base", OK: true}
			},
			L0:      []string{l0},
			CIState: func(context.Context) (string, error) { return "green", nil },
		}, nil
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	src := server.Source{Rehearse: app.RehearseCommand(ob, inputs)}
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	defer func() { cancel(); <-done }()

	recorded := func() (passed int, detail string) {
		_ = stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT passed, detail FROM onboarding_rehearsal WHERE project = 'demo'`).Scan(&passed, &detail)
		})
		return
	}

	var out, errb bytes.Buffer
	run([]string{"onboard", "rehearse", "demo"}, &out, &errb)
	first, _, _ := strings.Cut(out.String(), "\n")
	if !strings.Contains(first, "未通过") || !strings.Contains(out.String(), rehearse.StageDryRun) {
		t.Errorf("failing rehearsal must lead with the conclusion and name the stage: %q", out.String())
	}
	if p, d := recorded(); p != 0 || !strings.Contains(d, "未通过") {
		t.Errorf("failed rehearsal recorded as passed=%d %q", p, d)
	}

	l0 = "true"
	out.Reset()
	run([]string{"onboard", "rehearse", "demo"}, &out, &errb)
	first, _, _ = strings.Cut(out.String(), "\n")
	if !strings.Contains(first, "通过") || strings.Contains(first, "未通过") {
		t.Errorf("passing rehearsal conclusion: %q (stderr %q)", out.String(), errb.String())
	}
	if p, _ := recorded(); p != 1 {
		t.Errorf("passing rehearsal not recorded (passed=%d)", p)
	}
}
