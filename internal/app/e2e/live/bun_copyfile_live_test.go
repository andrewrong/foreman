package live

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/stage/check"
)

// TestBunInstallFromRamDiskCacheUnderRealSrt (D-550): the checkout and a cloned
// bun cache both sit on the RAM disk (the layout prepareCaches makes) and the
// install runs in the real srt. bun 1.4.5 with its default backend fails every
// package there ("failed copying files from cache to destination"); the command
// the program derives for the typescript profile must install. The argv is taken
// from check.LangWarms over the embedded typescript profile, not written here.
// Needs FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and FOREMAN_TEST_BUN_DIR (a
// directory holding bun 1.4.5), and a RAM disk as the short tmp root; on a disk
// filesystem or a newer bun the default backend works too and the test is green
// either way.
func TestBunInstallFromRamDiskCacheUnderRealSrt(t *testing.T) {
	srt, node, bunDir := os.Getenv("FOREMAN_TEST_SRT"), os.Getenv("FOREMAN_TEST_NODE_DIR"), os.Getenv("FOREMAN_TEST_BUN_DIR")
	if srt == "" || node == "" || bunDir == "" {
		t.Skip("FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR and FOREMAN_TEST_BUN_DIR must be set")
	}
	home := liveHome(t, "fmbn")
	repo, run, warm, cache := filepath.Join(home, "repo"), filepath.Join(home, "run"), filepath.Join(home, "warm"), filepath.Join(home, "cache")
	for _, d := range []string{filepath.Join(repo, "vendor"), run, warm, filepath.Join(home, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string][]byte{
		"package.json":                 []byte(`{"name":"lk","private":true,"version":"1.0.0","packageManager":"bun@1.4.5","dependencies":{"fixture-dep":"file:vendor/fixture-dep-1.0.0.tgz"}}`),
		"tsconfig.json":                []byte("{}"),
		"a.ts":                         nil,
		"vendor/fixture-dep-1.0.0.tgz": pnpmFixtureTarball(t),
	} {
		if err := os.WriteFile(filepath.Join(repo, name), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// The warm cache and bun.lock come from an install outside the sandbox;
	// the run's cache is a clone of it, as prepareCaches makes (cp -c).
	pre := exec.Command(filepath.Join(bunDir, "bun"), "install", "--backend=copyfile") // fixture preparation, not the command under test
	pre.Dir, pre.Env = repo, append(os.Environ(), "BUN_INSTALL_CACHE_DIR="+warm)
	if out, err := pre.CombinedOutput(); err != nil {
		t.Fatalf("warm install: %v\n%s", err, out)
	}
	if out, err := exec.Command("cp", "-cR", warm, cache).CombinedOutput(); err != nil {
		t.Fatalf("clone cache: %v\n%s", err, out)
	}
	if err := os.RemoveAll(filepath.Join(repo, "node_modules")); err != nil {
		t.Fatal(err)
	}

	ps, err := schema.LoadEmbedded()
	if err != nil {
		t.Fatal(err)
	}
	var argv []string
	for _, lw := range check.LangWarms(ps, repo) {
		if len(lw.Commands) > 0 && len(lw.Commands[0]) > 1 && lw.Commands[0][1] == "install" {
			argv = lw.Commands[0]
		}
	}
	if len(argv) == 0 || argv[0] != "bun" {
		t.Fatalf("typescript warm command %q, want a bun install", argv)
	}
	cmd := strings.Join(argv, " ")
	argv = append([]string{"/usr/bin/env", "BUN_INSTALL_CACHE_DIR=" + cache}, argv...)
	code, out := liveRunFor(t, 90*time.Second, srt, node, bunDir+":/usr/bin:/bin", []string{bunDir, cache}, repo, run, argv)
	if code != 0 || strings.Contains(out, "failed copying") {
		t.Errorf("%s = %d:\n%s", cmd, code, out)
	}
	if _, err := os.Stat(filepath.Join(repo, "node_modules", "fixture-dep", "index.js")); err != nil {
		t.Errorf("dependency not installed: %v", err)
	}
}
