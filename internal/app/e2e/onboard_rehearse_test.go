package e2e

import (
	"context"
	"database/sql"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	"github.com/andrewrong/foreman/internal/app/rehearse"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/pipeline/onboard"
	"github.com/andrewrong/foreman/internal/store/sqlite"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:onboard-rehearse-command-end-to-end (D-425): the rehearsal request
// reaches the daemon over its socket, runs over a real git repository, comes
// back as the Chinese conclusion-first report and leaves the record that
// admission item S7 reads (with the base sha and the config hash, D-425).
func TestOnboardRehearseCommandEndToEnd(t *testing.T) {
	t.Parallel()
	home, err := os.MkdirTemp(testkit.ShortRoot(), "fmt")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(home)
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o755); err != nil { // the daemon's socket lives there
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
	ob := &onboard.Onboarding{DB: stores.Global, Clock: clk}

	l0 := "false"
	inputs := func(_ context.Context, project string) (rehearse.Inputs, error) {
		return rehearse.Inputs{
			Project: project, Sources: []string{repo}, Branch: "main", BaseSHA: "abc123", ConfigHash: "cfg-1",
			Acc: rehearse.DefaultAcc(), L0: []string{l0},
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

	recorded := func() (passed int, detail, sha, cfg string) {
		_ = stores.Global.Read(context.Background(), func(tx *sql.Tx) error {
			return tx.QueryRow(`SELECT passed, detail, base_sha, config_hash FROM onboarding_rehearsal WHERE project = 'demo'`).Scan(&passed, &detail, &sha, &cfg)
		})
		return
	}
	sock := server.SocketPath(home)

	out, err := client.OnboardRehearse(ctx, sock, "demo")
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ := strings.Cut(out, "\n")
	if !strings.Contains(first, "未通过") || !strings.Contains(out, rehearse.StageDryRun) {
		t.Errorf("failing rehearsal must lead with the conclusion and name the stage: %q", out)
	}
	if p, d, _, _ := recorded(); p != 0 || !strings.Contains(d, "未通过") {
		t.Errorf("failed rehearsal recorded as passed=%d %q", p, d)
	}

	l0 = "true"
	out, err = client.OnboardRehearse(ctx, sock, "demo")
	if err != nil {
		t.Fatal(err)
	}
	first, _, _ = strings.Cut(out, "\n")
	if !strings.Contains(first, "通过") || strings.Contains(first, "未通过") {
		t.Errorf("passing rehearsal conclusion: %q", out)
	}
	if p, _, sha, cfg := recorded(); p != 1 || sha != "abc123" || cfg != "cfg-1" {
		t.Errorf("passing rehearsal record: passed=%d sha=%q cfg=%q", p, sha, cfg)
	}
}
