package live

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func liveRun(t *testing.T, srt, node, path string, read []string, repo, run string, argv []string) (int, string) {
	t.Helper()
	return liveRunFor(t, 3*time.Minute, srt, node, path, read, repo, run, argv)
}

// liveRunFor is liveRun with its own hang-guard deadline.
func liveRunFor(t *testing.T, limit time.Duration, srt, node, path string, read []string, repo, run string, argv []string) (int, string) {
	t.Helper()
	l, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run, DenyWrite: []string{filepath.Join(filepath.Dir(repo), "db")},
		SessionGit: policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"},
		Path:       path, ReadPaths: append(read, node),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), limit) // hang-guard
	defer cancel()
	var out bytes.Buffer
	ex, err := l.Run(ctx, pol, argv, launch.IO{Stdout: &out, Stderr: &out})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	return ex.Code, out.String()
}

// TestDependencyDirsWritableUnderRealSrt (D-545): stock srt denies writes to
// .vscode, .idea, .mcp.json, rc files and the like anywhere beneath its working
// directory, so `bun install` of a package that ships .vscode/settings.json
// fails with EPERM inside node_modules. Under the build made by
// tools/srt-depdirs-patch.sh those names are writable beneath node_modules,
// while the project's own .vscode, .idea, rc files and .git/hooks stay denied
// in both builds. Skips without both srt builds.
func TestDependencyDirsWritableUnderRealSrt(t *testing.T) {
	stock, patched, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_SRT_DEPDIRS"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if stock == "" || patched == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT, FOREMAN_TEST_SRT_DEPDIRS and FOREMAN_TEST_NODE_DIR must be set")
	}
	home := liveHome(t, "fmdd")
	repo, run := filepath.Join(home, "repo"), filepath.Join(home, "run")
	for _, d := range []string{filepath.Join(repo, "web", "src"), filepath.Join(repo, ".git"), run, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dep := `mkdir -p node_modules/p/.vscode node_modules/p/.claude/agents && echo a > node_modules/p/.vscode/settings.json && echo b > node_modules/p/.mcp.json && echo c > node_modules/p/.claude/agents/x.md`
	own := map[string]string{
		"own .vscode":      `mkdir -p .vscode && echo a > .vscode/settings.json`,
		"own .idea":        `mkdir -p src/.idea && echo a > src/.idea/x`,
		"own shell rc":     `echo a > .zshrc`,
		"own .mcp.json":    `echo a > .mcp.json`,
		"own git hooks":    `mkdir -p .git/hooks && echo a > .git/hooks/pre-commit`,
		"nested git hooks": `mkdir -p node_modules/p/.git/hooks && echo a > node_modules/p/.git/hooks/h`,
	}
	const path = "/usr/bin:/bin"
	if code, out := liveRun(t, stock, node, path, nil, repo, run, []string{"/bin/sh", "-c", dep}); code == 0 || !strings.Contains(out, "not permitted") {
		t.Errorf("stock srt: dependency write = %d %q, want an Operation not permitted failure (the cause of the install EPERM)", code, out)
	}
	if code, out := liveRun(t, patched, node, path, nil, repo, run, []string{"/bin/sh", "-c", dep}); code != 0 {
		t.Errorf("patched srt: dependency write = %d %q, want success", code, out)
	}
	for name, script := range own {
		for build, srt := range map[string]string{"stock": stock, "patched": patched} {
			if code, out := liveRun(t, srt, node, path, nil, repo, run, []string{"/bin/sh", "-c", script}); code == 0 {
				t.Errorf("%s srt: %s write succeeded (%q), want denied", build, name, out)
			}
		}
	}
}

// TestPnpm12InstallLockUnderRealSrt (D-545): pnpm 12 takes its store operation
// lock under XDG_RUNTIME_DIR, else in a fixed system temp path the sandbox
// denies (ERR_PNPM_STORE_DIR_OPEN_OPERATION_LOCK). Under the real srt an install
// of a project with one file: dependency must get past the lock. Gated by
// FOREMAN_TEST_PNPM12_DIR (directory holding a pnpm 12 executable), FOREMAN_TEST_SRT
// and FOREMAN_TEST_NODE_DIR.
func TestPnpm12InstallLockUnderRealSrt(t *testing.T) {
	pnpmDir, srt, node := os.Getenv("FOREMAN_TEST_PNPM12_DIR"), os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if pnpmDir == "" || srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_PNPM12_DIR, FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	home := liveHome(t, "fmpl")
	repo, run := filepath.Join(home, "repo"), filepath.Join(home, "run")
	for _, d := range []string{repo, run, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "package.json"), []byte(`{"name":"lk","private":true,"version":"1.0.0","dependencies":{"fixture-dep":"file:vendor/fixture-dep-1.0.0.tgz"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(repo, "vendor"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "vendor", "fixture-dep-1.0.0.tgz"), pnpmFixtureTarball(t), 0o600); err != nil {
		t.Fatal(err)
	}
	code, out := liveRun(t, srt, node, pnpmDir+":/usr/bin:/bin", []string{pnpmDir}, repo, run, []string{"pnpm", "install", "--offline"})
	if strings.Contains(out, "OPERATION_LOCK") {
		t.Fatalf("pnpm install failed on its store operation lock (code %d):\n%s", code, out)
	}
}
