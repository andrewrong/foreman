package bpfault

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/clock"
)

// brokenMainWorld is a blueprint world whose default branch already fails
// TestOld, in a package the requirement does not touch.
func brokenMainWorld(t *testing.T) (*app.App, *clock.Fake, string) {
	t.Helper()
	f := NewFixture(t)
	dir := filepath.Join(f.Work, "old")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const src = "package old\n\nimport \"testing\"\n\nfunc TestOld(t *testing.T) { t.Fatal(\"broken on main\") }\n"
	if err := os.WriteFile(filepath.Join(dir, "old_test.go"), []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	f.Must(f.Git.Run(ctx, f.Work, "add", "-A"))
	f.Must(f.Git.Run(ctx, f.Work, "commit", "-m", "break main"))
	f.Must(f.Git.Run(ctx, f.Work, "push", f.Remote, "HEAD:refs/heads/main"))
	clk := clock.NewFake(time.Unix(1_800_000_000, 0))
	_, ghURL := NewFakeGitHub(t, func(branch string) string { return f.RemoteSHA("refs/heads/" + branch) })
	cfg := f.Config(clk, ghURL, nil)
	win := filepath.Join(cfg.Home, "windows", "p-req")
	if err := os.MkdirAll(win, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(win, "window.toml"), []byte("kind = \"req\"\nproject = \"p\"\ncwd = \"/tmp\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := app.Compose(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a, clk, cfg.Home
}

// wantBrokenNote checks the one note the project's requirement window has
// waiting for the test broken on main (D-682).
func wantBrokenNote(t *testing.T, home string) {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(home, "windows", "p-req", "mailbox", "*.note"))
	if len(files) != 1 {
		t.Fatalf("%d window notes, want one", len(files))
	}
	raw, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"项目 p", "TestOld", "提一个修复需求"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("window note lacks %q:\n%s", want, raw)
		}
	}
}

// test:baseline-failure-opens-no-repair (D-676): a test that fails on the
// default branch too is still waived, the requirement goes on to merged, no
// repair requirement is created and `foreman status` shows the failing test.
func TestBaselineFailureOpensNoRepair(t *testing.T) {
	t.Parallel()
	a, clk, home := brokenMainWorld(t)
	InsertBlueprintReq(t, a)
	DriveBlueprint(t, a, clk, 120, "done")
	var n int
	Query(t, a, `SELECT count(*) FROM requirements`, &n)
	if n != 1 {
		t.Errorf("%d requirements, want only the submitted one", n)
	}
	wantBrokenNote(t, home)
	status := strings.Join(a.IssueLines(), "\n")
	for _, want := range []string{"项目 p", "R-m1", "TestOld", "已豁免"} {
		if !strings.Contains(status, want) {
			t.Errorf("foreman status lacks %q:\n%s", want, status)
		}
	}
}

// test:health-test-failure-only-reported (D-676): a health check that finds
// failing tests on the default branch creates no requirement, keeps the code
// gate open and shows the tests in `foreman status`.
func TestHealthTestFailureOnlyReported(t *testing.T) {
	t.Parallel()
	a, _, home := brokenMainWorld(t)
	if !a.HealthTick(context.Background(), io.Discard) {
		t.Fatal("health check did not run")
	}
	var n int
	Query(t, a, `SELECT count(*) FROM requirements`, &n)
	if n != 0 {
		t.Errorf("%d requirements after a failing health check, want none", n)
	}
	wantBrokenNote(t, home)
	status := strings.Join(a.HealthLines(), "\n")
	for _, want := range []string{"项目 p", "TestOld", "不暂停派发"} {
		if !strings.Contains(status, want) {
			t.Errorf("foreman status lacks %q:\n%s", want, status)
		}
	}
}
