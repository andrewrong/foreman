package live

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
)

// TestPnpmWarmOfflineInstallUnderRealSrt (D-547): the warm-up and the L0 prepare
// of a pnpm project, both under the real srt with the policy the pipeline builds
// from the real typescript profile, for pnpm 12 and pnpm 10. The project has a
// registry dependency and minimumReleaseAge, which makes pnpm 12 read registry
// metadata even for a frozen-lockfile install: the metadata and the store must
// both come from the warmed cache (a run's HOME is private and empty), and each
// pnpm version must find them under the variable names it reads (pnpm 12:
// pnpm_config_*, pnpm 10: npm_config_*). Needs the network for the warm-up.
//
// Gated by FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and, per version,
// FOREMAN_TEST_PNPM12_DIR / FOREMAN_TEST_PNPM10_DIR (a directory holding the
// pnpm executable).
func TestPnpmWarmOfflineInstallUnderRealSrt(t *testing.T) {
	srt, node := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR")
	if srt == "" || node == "" {
		t.Skip("FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR must be set")
	}
	for _, v := range []struct{ name, env string }{{"pnpm12", "FOREMAN_TEST_PNPM12_DIR"}, {"pnpm10", "FOREMAN_TEST_PNPM10_DIR"}} {
		t.Run(v.name, func(t *testing.T) {
			dir := os.Getenv(v.env)
			if dir == "" {
				t.Skip(v.env + " is not set")
			}
			pnpmWarmThenOfflineInstall(t, srt, node, dir)
		})
	}
}

func pnpmWarmThenOfflineInstall(t *testing.T, srt, node, pnpmDir string) {
	home := liveHome(t, "fmpw")
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", home).Run() })
	src, master, run, db := filepath.Join(home, "src"), filepath.Join(home, "cache"), filepath.Join(home, "run"), filepath.Join(home, "db")
	path := pnpmDir + ":" + node + ":/usr/bin:/bin"
	vc := exec.Command(filepath.Join(pnpmDir, "pnpm"), "--version")
	vc.Dir, vc.Env = home, []string{"PATH=" + path, "HOME=" + filepath.Join(home, "seedhome")}
	version, err := vc.Output()
	if err != nil {
		t.Fatalf("pnpm --version: %v", err)
	}
	files := map[string]string{
		"package.json":        `{"name":"ws","private":true,"packageManager":"pnpm@` + strings.TrimSpace(string(version)) + `"}`,
		"pnpm-workspace.yaml": "packages:\n  - web\nminimumReleaseAge: 10080\n",
		"web/package.json":    `{"name":"web","private":true,"dependencies":{"is-number":"7.0.0"}}`,
		"web/tsconfig.json":   "{}\n",
	}
	for n, body := range files {
		p := filepath.Join(src, n)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{master, run, db} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	{
		seed := exec.Command(filepath.Join(pnpmDir, "pnpm"), "install", "--lockfile-only")
		seed.Dir = src
		seed.Env = []string{"PATH=" + path, "HOME=" + filepath.Join(home, "seedhome")}
		if out, err := seed.CombinedOutput(); err != nil {
			t.Fatalf("pnpm install --lockfile-only: %v\n%s", err, out)
		}
	}

	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	l, err := launch.Launcher{SrtPath: srt, NodeDir: node}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	git := policy.SessionGit{Name: "foreman-session", Email: "foreman-session@users.noreply.example", DefaultBranch: "main"}
	langs := stagecheck.LangWarms(profiles, src)
	if len(langs) != 1 || langs[0].Dir != "web" {
		t.Fatalf("language warm-ups %+v", langs)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute) // hang-guard
	defer cancel()
	sb := &launch.LangSandbox{Launcher: l, Inputs: policy.Inputs{Path: path, ReadPaths: []string{pnpmDir, node}, Families: policy.AllFamilies(),
		DenyWrite: []string{db}, SessionGit: git}}
	res, err := launch.WarmCache(ctx, launch.Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: langs})
	if err != nil || !res.Warmed || len(res.LangFailed) != 0 {
		t.Fatalf("warm = %+v, %v\n%s", res, err, res.Log)
	}

	// The L0 prepare: a fresh checkout, no package hosts, the profile's own step.
	checkout := filepath.Join(home, "checkout")
	if out, err := exec.Command("cp", "-R", src, checkout).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// A requirement that changes its dependency inputs (a tool upgrade): the dependency
	// inputs differ from the warm version's, so the run installs for real (D-180)
	// from a private clone of the cache instead of linking the captured tree.
	for _, nm := range []string{"node_modules", "web/node_modules"} {
		_ = os.RemoveAll(filepath.Join(checkout, nm))
	}
	lock, err := os.OpenFile(filepath.Join(checkout, "web", "package.json"), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = lock.WriteString("\n")
	_ = lock.Close()
	pol, err := policy.New(policy.Inputs{SessionRepo: checkout, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master, db}, Path: path,
		ReadPaths: []string{pnpmDir, node}, LangCaches: model.LangCaches(profiles), SessionGit: git})
	if err != nil {
		t.Fatal(err)
	}
	argv := []string{"pnpm", "install", "--frozen-lockfile", "--offline"}
	var out bytes.Buffer
	ex, err := l.Run(ctx, pol, argv, launch.IO{Stdout: &out, Stderr: &out, Dir: "web"})
	if err != nil || ex.Code != 0 {
		t.Fatalf("%v = %+v, %v\n%s\nwarm log:\n%s", argv, ex, err, out.String(), res.Log)
	}
	if _, err := os.Stat(filepath.Join(checkout, "web", "node_modules", "is-number", "index.js")); err != nil {
		t.Errorf("dependency not installed: %v\n%s", err, out.String())
	}
}
