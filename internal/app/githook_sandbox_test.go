package app

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:session-hooks-run-in-the-sandbox (D-704): under the daemon's session
// policy and the real launcher, git in the session repo runs the hook, which
// reaches gitleaks in the run's bin directory and refuses the commit; the
// owner's term lists cannot be read. Runs only with FOREMAN_TEST_SRT and
// FOREMAN_TEST_NODE_DIR.
func TestSessionHooksRunInTheSandbox(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("set FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR")
	}
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(testkit.ShortDir(t, "hs"))
	if err != nil {
		t.Fatal(err)
	}
	home, run := filepath.Join(root, "h"), filepath.Join(root, "r")
	mirror, work := filepath.Join(home, "projects", "p", "repo.git"), filepath.Join(root, "w")
	repo := filepath.Join(home, "projects", "p", "sessions", "r1")
	integ := filepath.Join(home, "projects", "p", "integ")
	testkit.WriteFiles(t, home, map[string]string{"config/terms.txt": "zebrawood\n", "config/projects/p.terms.txt": "heliotrope\n",
		"db/x": "", "logs/x": "", "runs-failed/x": "", "windows/x": "", "inbox/x": "", "projects/p/integ/x": "", "cache/p/x": ""})
	testkit.WriteFiles(t, work, map[string]string{"a.txt": "a\n"})
	runner, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "gh"), Clock: clock.Real(),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][]string{{"", "init", "-q", "--bare", "-b", "main", mirror}, {work, "init", "-q", "-b", "main"},
		{work, "add", "-A"}, {work, "commit", "-qm", "seed"}, {work, "push", "-q", mirror, "HEAD:refs/heads/main"}} {
		if _, err := runner.Run(ctx, c[0], c[1:]...); err != nil {
			t.Fatal(err)
		}
	}
	ident := wsgit.Identity{Name: "s", Email: "s@users.noreply.example"}
	if _, err := session.Create(ctx, runner, session.OpenMirror(runner, mirror), repo, session.Spec{ReqID: "r1", BaseBranch: "main", Identity: ident}); err != nil {
		t.Fatal(err)
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gitleaks, err := leaks.Binary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(run, "bin")
	for name, src := range map[string]string{"foreman": self, leaks.SessionName: gitleaks} {
		testkit.WriteFileMode(t, filepath.Join(bin, name), testkit.ReadFile(t, src), 0o700)
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{Home: home, Project: "p", OwnerHome: filepath.Join(root, "owner"), Path: "/usr/bin:/bin:" + filepath.Dir(git),
		SessionGit: ident}
	testkit.WriteFiles(t, cfg.OwnerHome, map[string]string{"x": ""})
	in := sessionPolicy(cfg, integ, mirror, "main")
	in.SessionRepo, in.RunTmp, in.Path = repo, run, bin+":"+cfg.Path
	pol, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte("foreman fake credential"))
	value := base64.RawURLEncoding.EncodeToString(sum[:])
	testkit.WriteFiles(t, repo, map[string]string{"cfg.txt": "api_" + `key = "` + value + `"` + "\n"})
	script := `cd "$0" && git add -A && { git commit -qm add; echo commit=$?; }
for f in config/terms.txt config/projects/p.terms.txt; do cat "$1/$f"; done; echo named=$(env | grep -ci terms)`
	cmdCtx, cancel := context.WithTimeout(ctx, 2*time.Minute) // hang-guard
	defer cancel()
	var out strings.Builder
	if _, err := launcher.Run(cmdCtx, pol, []string{"sh", "-c", script, repo, home},
		launch.IO{Stdout: &out, Stderr: &out, ExtraEnv: map[string]string{"FOREMAN_TEST_HOOK": "1"}}); err != nil {
		t.Fatalf("launch: %v", err)
	}
	got := out.String()
	for _, want := range []string{"commit=1", "cfg.txt:1: generic-api-key [gitleaks]", "Operation not permitted", "named=0"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q missing from:\n%s", want, got)
		}
	}
	if strings.Contains(got, "zebrawood") || strings.Contains(got, "heliotrope") || strings.Contains(got, value) {
		t.Errorf("a term list or the matched value was read:\n%s", got)
	}
}
