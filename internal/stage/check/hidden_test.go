package check

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/session"
)

const submodules = "[submodule \"sub\"]\n\tpath = vendor/sub\n\turl = ./sub\n"

// gitlink points vendor/sub of dir at HEAD and commits. The pointer is staged by
// hand, so the repository's ignore setting cannot keep it out of the commit.
func (w *world) gitlink(dir string) {
	w.t.Helper()
	ctx := context.Background()
	head, err := w.git.Line(ctx, dir, "rev-parse", "HEAD")
	if err != nil {
		w.t.Fatal(err)
	}
	testkit.Mkdir(w.t, filepath.Join(dir, "vendor", "sub"))
	for _, args := range [][]string{{"update-index", "--add", "--cacheinfo", "160000," + head + ",vendor/sub"}, {"commit", "-q", "-m", "gitlink"}} {
		if _, err := w.git.Run(ctx, dir, args...); err != nil {
			w.t.Fatal(err)
		}
	}
}

// check:forbidden-paths (G-05): a repository cannot hide a moved submodule
// pointer from the gate with its own "ignore = all", nor the old path of a
// forbidden file by renaming it.
func TestForbiddenPathsSeeThroughRepositorySettings(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	// The setting the integration checkout has from the start is the one git
	// reads there.
	w := newWorldSeeded(t, nil, map[string]string{".gitmodules": submodules + "\tignore = all\n", "guarded/keep.txt": "one\ntwo\nthree\n"})
	run := func(dir string, args ...string) {
		if _, err := w.git.Run(ctx, dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	// main gets the submodule, and the session starts from there
	remote := filepath.Join(w.root, "remote.git")
	other := filepath.Join(t.TempDir(), "other")
	run("", "clone", "--quiet", remote, other)
	w.gitlink(other)
	run(other, "push", "-q", "origin", "HEAD:refs/heads/main")
	run(w.sess.Dir, "fetch", "-q", remote, "main")
	run(w.sess.Dir, "reset", "-q", "--hard", "FETCH_HEAD")
	if err := session.OpenMirror(w.git, session.MirrorDir(w.git.Home(), "p")).Update(ctx); err != nil {
		t.Fatal(err)
	}
	if err := w.integ.SyncFromMirror(ctx); err != nil {
		t.Fatal(err)
	}
	// the change: move the submodule and move a file out of guarded/
	run(w.sess.Dir, "mv", "guarded/keep.txt", "moved.txt")
	w.gitlink(w.sess.Dir)

	w.env.Forbidden = []string{"vendor/**", "guarded/**"}
	r := w.req()
	r.Commands = [][]string{{"true"}}
	ev := checkWant(t, w.env, r, model.EventCheckFail)
	if len(ev.FailingTests) != 1 || ev.FailingTests[0] != "forbidden-paths" ||
		!strings.Contains(ev.LogTail, "vendor/sub") || !strings.Contains(ev.LogTail, "guarded/keep.txt") {
		t.Errorf("failing tests %q, log tail %q", ev.FailingTests, ev.LogTail)
	}
}

// The coder's own L0 run lists what it changed through the same settings,
// whether the base or the change itself brings them.
func TestL0ChangedFilesSeeThroughRepositorySettings(t *testing.T) {
	t.Parallel()
	for name, onBase := range map[string]bool{"ignore set on the base": true, "ignore added by the change": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			gitmodules := submodules
			if onBase {
				gitmodules += "\tignore = all\n"
			}
			repo, git := scriptRepo(t, map[string]string{".gitmodules": gitmodules}, nil)
			testkit.Mkdir(t, filepath.Join(repo, "vendor", "sub"))
			git("update-index", "--add", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+",vendor/sub")
			git("commit", "-q", "-m", "link")
			base := git("rev-parse", "HEAD")
			want := []string{"vendor/sub"}
			if !onBase {
				testkit.WriteFile(t, filepath.Join(repo, ".gitmodules"), submodules+"\tignore = all\n")
				git("add", ".gitmodules")
				want = []string{".gitmodules", "vendor/sub"}
			}
			git("update-index", "--cacheinfo", "160000,"+base+",vendor/sub")
			git("commit", "-q", "-m", "moved")
			files, err := changedFiles(context.Background(), repo, base)
			if err != nil || !slices.Equal(files, want) {
				t.Errorf("changedFiles = %q, %v; want %q", files, err, want)
			}
		})
	}
}

// The L0 state sees an uncommitted move of a submodule's checkout, which "git
// add -A" leaves out under "ignore = all": the gate refuses a result whose
// pointer moved after the script passed (D-701).
func TestL0GateSeesSubmodulePointerMove(t *testing.T) {
	t.Parallel()
	repo, git := scriptRepo(t, map[string]string{".gitmodules": submodules + "\tignore = all\n"}, nil)
	sub := filepath.Join(repo, "vendor", "sub")
	testkit.Mkdir(t, sub)
	testkit.InitRepo(t, sub)
	testkit.Git(t, sub, "commit", "-q", "--allow-empty", "-m", "one")
	git("update-index", "--add", "--cacheinfo", "160000,"+testkit.Git(t, sub, "rev-parse", "HEAD")+",vendor/sub")
	git("commit", "-q", "-m", "link")
	_, code, runDir := runScript(t, repo, ScriptRequest{Commands: [][]string{{"true"}}, Enforce: true})
	if code != 0 {
		t.Fatalf("script exit %d", code)
	}
	if p, w := L0Gate(context.Background(), runDir, ""); p != "" || w != "" {
		t.Fatalf("unchanged tree: %q %q", p, w)
	}
	testkit.Git(t, sub, "commit", "-q", "--allow-empty", "-m", "two")
	if p, _ := L0Gate(context.Background(), runDir, ""); p == "" {
		t.Error("the gate let a moved submodule pointer through")
	}
}

// A change cannot switch off its own checks by marking its files generated in
// .gitattributes (D-701).
func TestL0RunsRootsTheChangeMarksGenerated(t *testing.T) {
	t.Parallel()
	base := seedMultiLang()
	base["go.mod"] = "module example.test/m\n\ngo 1.21\n"
	repo, _ := scriptRepo(t, base, map[string]string{
		".gitattributes": "*.go linguist-generated\n",
		"pa/a.go":        "package pa\n\nfunc A() int { return 3 }\n",
	})
	_, code, runDir := runScript(t, repo, ScriptRequest{Profiles: testProfiles()})
	logged, _ := os.ReadFile(filepath.Join(runDir, L0CheckLog))
	if code != 0 || !strings.Contains(string(logged), "args=./pa") {
		t.Errorf("exit %d, the go root did not run:\n%s", code, logged)
	}
}
