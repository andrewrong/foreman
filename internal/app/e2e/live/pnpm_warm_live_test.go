package live

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
	stagecheck "github.com/andrewrong/foreman/internal/stage/check"
	"github.com/andrewrong/foreman/internal/testkit"
)

// pnpmFixtureTarball is a package tarball with one file, used as a file:
// dependency so the test needs no registry.
func pnpmFixtureTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range map[string]string{
		"package/package.json": `{"name":"fixture-dep","version":"1.0.0","main":"index.js"}`,
		"package/index.js":     "module.exports = 1\n",
	} {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The warm-up of the real typescript profile with the real pnpm leaves the
// package store in the project cache, and a run that clones that cache can then
// `pnpm install --frozen-lockfile --offline` a fresh checkout (the L0 prepare
// step). pnpm ignored the store variable the profile once named, kept its store
// under the warm-up's HOME and lost it; the run then failed offline with
// ERR_PNPM_NO_OFFLINE_TARBALL while the warm-up reported success.
//
// Gated by FOREMAN_TEST_PNPM_DIR, the directory holding the pnpm executable
// (a mise install of pnpm); skipped otherwise.
func TestPnpmWarmStoreServesOfflineInstall(t *testing.T) {
	dir := os.Getenv("FOREMAN_TEST_PNPM_DIR")
	if dir == "" {
		t.Skip("FOREMAN_TEST_PNPM_DIR (directory with the pnpm executable) is not set")
	}
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", root).Run(); _ = os.RemoveAll(root) })
	path := dir + ":/usr/bin:/bin"
	version, err := exec.Command(filepath.Join(dir, "pnpm"), "--version").Output()
	if err != nil {
		t.Skipf("pnpm does not run: %v", err)
	}
	src, run, master := filepath.Join(root, "src"), filepath.Join(root, "run"), filepath.Join(root, "cache")
	files := map[string]string{
		"package.json":                 `{"name":"ws","private":true,"packageManager":"pnpm@` + strings.TrimSpace(string(version)) + `"}`,
		"pnpm-workspace.yaml":          "packages:\n  - web\n",
		"web/package.json":             `{"name":"web","private":true,"dependencies":{"fixture-dep":"file:../vendor/fixture-dep-1.0.0.tgz"}}`,
		"web/tsconfig.json":            "{}\n",
		"web/src/a.ts":                 "export const a = 1\n",
		"vendor/fixture-dep-1.0.0.tgz": string(pnpmFixtureTarball(t)),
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
	for _, d := range []string{master, run, filepath.Join(root, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pnpm := func(wd string, env []string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(dir, "pnpm"), args...)
		cmd.Dir, cmd.Env = wd, append([]string{"PATH=" + path, "HOME=" + filepath.Join(root, "seedhome")}, env...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("pnpm %v: %v\n%s", args, err, out)
		}
	}
	pnpm(src, []string{"npm_config_store_dir=" + filepath.Join(root, "seedstore")}, "install", "--lockfile-only")
	if _, err := os.Stat(filepath.Join(src, "pnpm-lock.yaml")); err != nil {
		t.Fatal(err)
	}

	profiles, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	git := policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}
	langs := stagecheck.LangWarms(profiles, src)
	if len(langs) != 1 || langs[0].Lang != "typescript" || langs[0].Dir != "web" || langs[0].Commands[0][0] != "pnpm" {
		t.Fatalf("language warm-ups %+v", langs)
	}
	sb := &launch.LangSandbox{Launcher: launch.Launcher{PassThrough: true},
		Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(root, "db")}, SessionGit: git}}
	res, err := launch.WarmCache(context.Background(), launch.Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: langs})
	if err != nil || !res.Warmed || len(res.LangFailed) != 0 {
		t.Fatalf("warm = %+v, %v\n%s", res, err, res.Log)
	}

	// The L0 run: a fresh checkout (no node_modules), the cloned cache, offline.
	checkout := filepath.Join(root, "checkout")
	if out, err := exec.Command("cp", "-R", src, checkout).CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, nm := range []string{"node_modules", "web/node_modules"} {
		_ = os.RemoveAll(filepath.Join(checkout, nm))
	}
	pol, err := policy.New(policy.Inputs{SessionRepo: checkout, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master}, Path: path,
		LangCaches: model.LangCaches(profiles), SessionGit: git})
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	ex, err := launch.Launcher{PassThrough: true}.Run(context.Background(), pol,
		[]string{"pnpm", "install", "--frozen-lockfile", "--offline"}, launch.IO{Stdout: &out, Stderr: &out, Dir: "web"})
	if err != nil || ex.Code != 0 {
		t.Fatalf("offline install = %+v, %v\n%s", ex, err, out.String())
	}
	if _, err := os.Stat(filepath.Join(checkout, "web", "node_modules", "fixture-dep", "index.js")); err != nil {
		t.Errorf("the dependency was not installed from the store: %v\n%s", err, out.String())
	}
}
