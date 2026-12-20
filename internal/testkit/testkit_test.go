package testkit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestTestkitHelpers drives each helper through its public entry point and
// checks the result a calling test actually receives.
func TestTestkitHelpers(t *testing.T) {
	t.Run("write file", writeFileCase)
	t.Run("write files", writeFilesCase)
	t.Run("mkdir and read file", readAndMkdirCase)
	t.Run("git ignores the caller environment", gitCase)
	t.Run("new repo holds one commit with the files", newRepoCase)
	t.Run("short dir is short and removed after the test", shortDirCase)
}

func writeFileCase(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a", "b", "f.txt")
	testkit.WriteFile(t, p, "hello")
	got, err := os.ReadFile(p)
	if err != nil || string(got) != "hello" {
		t.Fatalf("read back = %q, %v", got, err)
	}
	if st, _ := os.Stat(p); st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	sh := filepath.Join(t.TempDir(), "run.sh")
	testkit.WriteFileMode(t, sh, "#!/bin/sh\n", 0o755)
	if st, _ := os.Stat(sh); st.Mode().Perm() != 0o755 {
		t.Errorf("script mode = %v, want 0755", st.Mode().Perm())
	}
}

func readAndMkdirCase(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "b")
	testkit.Mkdir(t, dir)
	if st, err := os.Stat(dir); err != nil || !st.IsDir() {
		t.Fatalf("Mkdir did not create %s: %v", dir, err)
	}
	testkit.WriteFile(t, filepath.Join(dir, "f"), "body\n")
	if got := testkit.ReadFile(t, filepath.Join(dir, "f")); got != "body\n" {
		t.Errorf("ReadFile = %q", got)
	}
}

func writeFilesCase(t *testing.T) {
	dir := t.TempDir()
	testkit.WriteFiles(t, dir, map[string]string{"x/one": "1", "two": "2"})
	for rel, want := range map[string]string{"x/one": "1", "two": "2"} {
		if got, _ := os.ReadFile(filepath.Join(dir, rel)); string(got) != want {
			t.Errorf("%s = %q, want %q", rel, got, want)
		}
	}
}

func gitCase(t *testing.T) {
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere"))
	t.Setenv("GIT_AUTHOR_NAME", "someone else")
	dir := t.TempDir()
	testkit.InitRepo(t, dir)
	testkit.WriteFile(t, filepath.Join(dir, "f"), "x")
	sha := testkit.CommitAll(t, dir, "first")
	if got := testkit.Git(t, dir, "rev-parse", "HEAD"); got != sha || len(sha) != 40 {
		t.Fatalf("HEAD = %q, CommitAll returned %q", got, sha)
	}
	if got := testkit.Git(t, dir, "log", "-1", "--format=%an <%ae>"); got != "t <t@users.noreply.example>" {
		t.Errorf("author = %q", got)
	}
	if got := testkit.Git(t, dir, "symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Errorf("branch = %q, want main", got)
	}
}

func newRepoCase(t *testing.T) {
	repo := testkit.NewRepo(t, map[string]string{"README.md": "demo\n", "src/m.go": "package m\n"})
	if got := testkit.Git(t, repo, "ls-files"); got != "README.md\nsrc/m.go" {
		t.Errorf("ls-files = %q", got)
	}
	if got := testkit.Git(t, repo, "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("commits = %q, want 1", got)
	}
}

func shortDirCase(t *testing.T) {
	// The directory depends on the exported roots; this case is about the default.
	t.Setenv("FOREMAN_TMP_ROOT", "")
	t.Setenv("RAM_ROOT", "")
	var dir string
	t.Run("inner", func(t *testing.T) {
		dir = testkit.ShortDir(t, "fmk")
		if !strings.HasPrefix(dir, "/tmp/fmk") || len(dir) > 30 {
			t.Errorf("dir = %q, want a short /tmp/fmk* path", dir)
		}
	})
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("dir %q survived its test: %v", dir, err)
	}
}
