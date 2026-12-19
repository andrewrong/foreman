package launch

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:kept-run-dir-empty-cache-refilled (D-351): a run directory that outlives
// its Run (a health or onboarding check keeps it) was first used before the
// project had a warm cache, or before its language cache existed, so its cache
// directory is an empty private one. When a warm version has that cache later,
// the next command must find the warm content there (the offline prepare reads
// it), not the stale empty directory; a directory with content stays as it is.
func TestKeptRunDirEmptyCacheRefilled(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fme")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	master, src, run, bin := filepath.Join(root, "cache"), filepath.Join(root, "src"), filepath.Join(root, "run"), filepath.Join(root, "bin")
	for _, d := range []string{master, filepath.Join(src, "web"), run, bin, filepath.Join(root, "db")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	tool := "#!/bin/sh\necho \"$1 in $(basename \"$PWD\")\" > \"$FAKE_STORE/installed\"\n"
	if err := os.WriteFile(filepath.Join(bin, "fakepm"), []byte(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	path := bin + ":/usr/bin:/bin"
	caches := map[string]string{"FAKE_STORE": "fake-store", "OTHER_STORE": "other-store"}
	pol, err := policy.New(policy.Inputs{SessionRepo: src, RunTmp: run, ProjectCacheDir: master, DenyWrite: []string{master}, Path: path,
		LangCaches: caches, SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	runCmd := func() string {
		t.Helper()
		var out bytes.Buffer
		ex, err := Launcher{PassThrough: true}.Run(context.Background(), pol,
			[]string{"sh", "-c", `echo "store=$FAKE_STORE"; cat "$FAKE_STORE/installed" 2>&1; echo mine > "$OTHER_STORE/own"`}, IO{Stdout: &out, Stderr: &out, Dir: "web"})
		if err != nil || ex.Code != 0 {
			t.Fatalf("run = %+v, %v\n%s", ex, err, out.String())
		}
		return out.String()
	}
	if first := runCmd(); !strings.Contains(first, "No such file") {
		t.Fatalf("before any warm cache the store must be empty, got %q", first)
	}
	sb := &LangSandbox{Launcher: Launcher{PassThrough: true}, Inputs: policy.Inputs{Path: path, DenyWrite: []string{filepath.Join(root, "db")},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}}}
	res, err := WarmCache(context.Background(), Warm{Master: master, Src: src, Commit: "c1", Path: path, Sandbox: sb, Langs: []LangWarm{
		{Lang: "typescript", Dir: "web", Caches: caches, Commands: [][]string{{"fakepm", "install"}}},
	}})
	if err != nil || !res.Warmed || len(res.LangFailed) > 0 {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	want := "store=" + pol.LangCache("fake-store") + "\ninstall in web\n"
	if got := runCmd(); got != want {
		t.Errorf("second run output %q, want %q (the warm store cloned into the kept empty directory)", got, want)
	}
	if b, err := os.ReadFile(filepath.Join(pol.LangCache("other-store"), "own")); err != nil || string(b) != "mine\n" {
		t.Errorf("a directory that holds content must be kept: %q, %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(pol.LangCache("fake-store"), "added"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := runCmd(); got != want {
		t.Errorf("third run output %q, want %q", got, want)
	}
	if _, err := os.Stat(filepath.Join(pol.LangCache("fake-store"), "added")); err != nil {
		t.Errorf("a cache with content must not be replaced again: %v", err)
	}
}
