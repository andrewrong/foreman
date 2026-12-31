package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/testkit"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

// test:session-hooks-stop-a-dirty-commit (D-704): in a session repo as foreman
// creates it, git itself refuses a commit whose staged content or message
// holds a secret, saying rule, file and line and how to fix it, never the
// value; a scanner that cannot run is said and lets the commit through; the
// owner's term list is not consulted; foreman's own git runs no hook.
func TestSessionHooksStopADirtyCommit(t *testing.T) {
	ctx := context.Background()
	root := testkit.ShortDir(t, "gh")
	runner, err := wsgit.New(wsgit.Config{Home: filepath.Join(root, "githome"), Clock: clock.Real(),
		Ident: &wsgit.Identity{Name: "seed", Email: "seed@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}
	git := func(dir string, args ...string) {
		t.Helper()
		if _, err := runner.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	mirror, work := filepath.Join(root, "repo.git"), filepath.Join(root, "work")
	testkit.WriteFiles(t, work, map[string]string{"a.txt": "a\n"})
	git("", "init", "-q", "--bare", "-b", "main", mirror)
	git(work, "init", "-q", "-b", "main")
	git(work, "add", "-A")
	git(work, "commit", "-qm", "seed")
	git(work, "push", "-q", mirror, "HEAD:refs/heads/main")
	repo, err := session.Create(ctx, runner, session.OpenMirror(runner, mirror), filepath.Join(root, "session"),
		session.Spec{ReqID: "r1", BaseBranch: "main", Identity: wsgit.Identity{Name: "s", Email: "s@users.noreply.example"}})
	if err != nil {
		t.Fatal(err)
	}

	// The session's bin directory: foreman and the pinned gitleaks.
	bin, noForeman := filepath.Join(root, "bin"), filepath.Join(root, "none")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gitleaks, err := leaks.Binary(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	testkit.WriteFiles(t, noForeman, map[string]string{".keep": ""})
	testkit.WriteFiles(t, bin, map[string]string{".keep": ""})
	for link, target := range map[string]string{
		filepath.Join(bin, "foreman"): self, filepath.Join(bin, leaks.SessionName): gitleaks,
		filepath.Join(noForeman, "git"): gitPath,
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	const term = "Zebrawood-Holdings"
	home := filepath.Join(root, "fh")
	testkit.WriteFiles(t, home, map[string]string{"config/terms.txt": term + "\n"})

	commit := func(path, message string, files map[string]string) (bool, string) {
		t.Helper()
		testkit.WriteFiles(t, repo.Dir, files)
		git("", "-C", repo.Dir, "add", "-A")
		cmd := exec.Command(gitPath, "-C", repo.Dir, "commit", "--allow-empty", "-qm", message)
		cmd.Env = []string{"PATH=" + path, "HOME=" + filepath.Join(root, "home"), "TMPDIR=" + root,
			"GIT_CONFIG_NOSYSTEM=1", "FOREMAN_HOME=" + home, "FOREMAN_TEST_RUN=1"}
		out, err := cmd.CombinedOutput()
		return err == nil, string(out)
	}
	full := bin + ":" + os.Getenv("PATH")

	// Built at run time, so no scan of this repository flags the source.
	sum := sha256.Sum256([]byte("foreman fake credential"))
	value := base64.RawURLEncoding.EncodeToString(sum[:])
	generic := "api_" + `key = "` + value + `"` + "\n"
	token := "ghp_" + strings.ReplaceAll(strings.ReplaceAll(value, "-", "a"), "_", "b")[:36]

	for _, c := range []struct {
		name, message string
		files         map[string]string
		want          []string
	}{
		{"gitleaks rule in a file", "add config", map[string]string{"cfg.txt": "x\n" + generic},
			[]string{"cfg.txt:2: generic-api-key [gitleaks]", "commit again"}},
		{"privguard rule in a file", "add note", map[string]string{"cfg.txt": "see /" + "Users/someone/notes.txt\n"},
			[]string{"cfg.txt:1: abs-path [P", "commit again"}},
		{"secret in the message", "rotate " + token, map[string]string{"cfg.txt": "clean\n"},
			[]string{"commit message", "[P", "commit again"}},
	} {
		ok, out := commit(full, c.message, c.files)
		if ok {
			t.Errorf("%s: committed:\n%s", c.name, out)
		}
		for _, want := range c.want {
			if !strings.Contains(out, want) {
				t.Errorf("%s: %q missing from:\n%s", c.name, want, out)
			}
		}
		if strings.Contains(out, value) || strings.Contains(out, token) || strings.Contains(out, "someone") {
			t.Errorf("%s: the message quotes the match:\n%s", c.name, out)
		}
	}

	if ok, out := commit(full, "about "+term, map[string]string{"cfg.txt": term + "\n"}); !ok || out != "" {
		t.Errorf("clean commit (a term is not the hook's to know): ok %v, output:\n%s", ok, out)
	}

	// No gitleaks here: said, never "clean", and the built-in rules still apply.
	if err := os.Remove(filepath.Join(bin, leaks.SessionName)); err != nil {
		t.Fatal(err)
	}
	ok, out := commit(full, "no scanner", map[string]string{"cfg.txt": generic})
	if !ok || !strings.Contains(out, "gitleaks was not run") || strings.Contains(out, "clean") {
		t.Errorf("missing gitleaks: ok %v, output:\n%s", ok, out)
	}
	// A scanner that crashes.
	testkit.WriteFileMode(t, filepath.Join(bin, leaks.SessionName), "#!/bin/sh\nexit 3\n", 0o700)
	ok, out = commit(full, "crash", map[string]string{"cfg.txt": "other\n"})
	if !ok || !strings.Contains(out, "could not run") {
		t.Errorf("crashing gitleaks: ok %v, output:\n%s", ok, out)
	}
	// No foreman at all.
	ok, out = commit(noForeman, "no foreman", map[string]string{"cfg.txt": "third\n"})
	if !ok || !strings.Contains(out, "could not run") {
		t.Errorf("missing foreman: ok %v, output:\n%s", ok, out)
	}

	// foreman's own git runs no hook.
	testkit.WriteFiles(t, repo.Dir, map[string]string{"own.txt": token + "\n"})
	git("", "-C", repo.Dir, "add", "-A")
	git("", "-C", repo.Dir, "commit", "-qm", "foreman's own")
}
