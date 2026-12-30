package integrate

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
	"github.com/andrewrong/foreman/internal/workspace/git"
)

// histDir is a repository opened as an integration directory, with the git
// processes started through it counted.
type histDir struct {
	*Dir
	starts *atomic.Int64
	// fake, when set, may answer a command instead of git.
	fake func(git.Command) (git.Result, bool)
}

func newHistDir(t *testing.T) *histDir {
	t.Helper()
	h := &histDir{starts: &atomic.Int64{}}
	r := newRunner(t, func(ctx context.Context, c git.Command) (git.Result, error) {
		h.starts.Add(1)
		if h.fake != nil {
			if res, ok := h.fake(c); ok {
				return res, nil
			}
		}
		return git.OSExec(ctx, c)
	})
	dir := t.TempDir()
	testkit.InitRepo(t, dir)
	h.Dir = &Dir{Path: dir, Default: "main", r: r}
	return h
}

func (h *histDir) commit(t *testing.T, msg string, files map[string]string) string {
	t.Helper()
	testkit.WriteFiles(t, h.Path, files)
	return testkit.CommitAll(t, h.Path, msg)
}

// awkwardHistory holds the shapes the history readers must not get wrong; it
// returns the root commit and the head.
func awkwardHistory(t *testing.T, h *histDir) (root, head string) {
	t.Helper()
	p := h.Path
	root = h.commit(t, "root", map[string]string{"keep.txt": "k\n", "old name.txt": "same content\nline\n"})
	h.commit(t, "awkward names", map[string]string{
		"with space.txt": "1", "new\nline.txt": "2", `q"uote's.txt`: "3", "中文 é.txt": "4", "-dash": "5", ":(glob)*": "6", " lead and trail ": "7",
		"bin.dat": "\x00\x01\x02\xff\n\x00", "empty.txt": "",
	})
	testkit.Git(t, p, "mv", "old name.txt", "renamed\tname.txt")
	testkit.CommitAll(t, p, "rename")
	testkit.CommitAll(t, p, "empty commit")
	if err := os.Symlink("keep.txt", filepath.Join(p, "link")); err != nil {
		t.Fatal(err)
	}
	testkit.CommitAll(t, p, "symlink\n\nbody line\n")
	// a gitlink, with .gitmodules asking diffs to ignore it
	testkit.WriteFile(t, filepath.Join(p, ".gitmodules"), "[submodule \"sub\"]\n\tpath = sub\n\turl = ./sub\n\tignore = all\n")
	testkit.Git(t, p, "add", ".gitmodules")
	testkit.Git(t, p, "update-index", "--add", "--cacheinfo", "160000,"+root+",sub")
	testkit.Git(t, p, "commit", "-q", "-m", "submodule")
	testkit.Git(t, p, "update-index", "--cacheinfo", "160000,"+testkit.Git(t, p, "rev-parse", "HEAD")+",sub")
	testkit.Git(t, p, "commit", "-q", "-m", "submodule moved")
	testkit.Git(t, p, "rm", "-q", "--cached", "link")
	testkit.WriteFile(t, filepath.Join(p, "link.tmp"), "now a file\n")
	if err := os.Rename(filepath.Join(p, "link.tmp"), filepath.Join(p, "link")); err != nil {
		t.Fatal(err)
	}
	testkit.Git(t, p, "add", "link")
	testkit.Git(t, p, "commit", "-q", "-m", "type change")
	// a merge: excluded itself, its two sides included
	testkit.Git(t, p, "checkout", "-q", "-b", "side", "HEAD~1")
	h.commit(t, "side %s \x01 subject", map[string]string{"side.txt": "s"})
	testkit.Git(t, p, "checkout", "-q", "main")
	h.commit(t, "main side", map[string]string{"main.txt": "m"})
	testkit.Git(t, p, "merge", "-q", "--no-ff", "-m", "merge", "side")
	testkit.Git(t, p, "commit", "-q", "--allow-empty", "--allow-empty-message", "-m", "")
	testkit.Git(t, p, "rm", "-q", "with space.txt")
	testkit.Git(t, p, "commit", "-q", "-m", "delete")
	return root, testkit.Git(t, p, "rev-parse", "HEAD")
}

// commitsPerCommit is the reader before D-697 (two processes per commit), the
// oracle of the one-log reader.
func commitsPerCommit(t *testing.T, d *Dir, base, head string) []Commit {
	t.Helper()
	ctx := context.Background()
	var out []Commit
	for _, sha := range strings.Fields(must(d.r.Run(ctx, d.Path, "rev-list", "--reverse", "--no-merges", base+".."+head))) {
		c := Commit{SHA: sha, Subject: must(d.r.Line(ctx, d.Path, "log", "-1", "--format=%s", sha))}
		parts := strings.Split(must(d.r.Run(ctx, d.Path, "diff-tree", "--root", "--no-commit-id", "--no-renames", "--name-status", "-r", "-z", sha)), "\x00")
		for i := 0; i+1 < len(parts); i += 2 {
			c.Files = append(c.Files, FileChange{Path: parts[i+1], Added: parts[i][0] == 'A', Deleted: parts[i][0] == 'D'})
		}
		out = append(out, c)
	}
	return out
}

func TestCommitsBetweenOneLog(t *testing.T) {
	t.Parallel()
	h := newHistDir(t)
	root, head := awkwardHistory(t, h)
	ctx := context.Background()
	// root..head, and a range that holds the root commit itself
	empty := testkit.Git(t, h.Path, "commit-tree", "-m", "unrelated", testkit.Git(t, h.Path, "hash-object", "-t", "tree", "-w", "/dev/null"))
	for _, base := range []string{root, empty, head} {
		want := commitsPerCommit(t, h.Dir, base, head)
		h.starts.Store(0)
		got, err := h.CommitsBetween(ctx, base, head)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("base %s:\n got %+v\nwant %+v", base, got, want)
		}
		if n := h.starts.Load(); n != 1 {
			t.Errorf("base %s: %d git processes, want 1", base, n)
		}
	}
	all, err := h.CommitsBetween(ctx, empty, head)
	mustErr(t, err)
	var paths []string
	for _, c := range all {
		for _, f := range c.Files {
			paths = append(paths, f.Path)
		}
	}
	for _, want := range []string{"keep.txt", "new\nline.txt", "renamed\tname.txt", "old name.txt", "link", " lead and trail "} {
		if !strings.Contains("\x00"+strings.Join(paths, "\x00")+"\x00", "\x00"+want+"\x00") {
			t.Errorf("changed paths lack %q", want)
		}
	}
}

func looseObject(t *testing.T, dir, rev string) {
	t.Helper()
	oid := testkit.Git(t, dir, "rev-parse", rev)
	if err := os.Remove(filepath.Join(dir, ".git", "objects", oid[:2], oid[2:])); err != nil {
		t.Fatal(err)
	}
}

// A git failure anywhere in the range is an error, never a shorter list.
func TestCommitsBetweenFailureIsAnError(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t.Run("missing tree of a middle commit", func(t *testing.T) {
		t.Parallel()
		h := newHistDir(t)
		root := h.commit(t, "root", map[string]string{"a": "1"})
		h.commit(t, "mid", map[string]string{"d/b": "2"})
		head := h.commit(t, "head", map[string]string{"c": "3"})
		looseObject(t, h.Path, head+"~1:d")
		if got, err := h.CommitsBetween(ctx, root, head); err == nil {
			t.Fatalf("no error, got %+v", got)
		}
	})
	t.Run("missing base", func(t *testing.T) {
		t.Parallel()
		h := newHistDir(t)
		head := h.commit(t, "root", map[string]string{"a": "1"})
		if got, err := h.CommitsBetween(ctx, strings.Repeat("1", 40), head); err == nil {
			t.Fatalf("no error, got %+v", got)
		}
	})
	sha := strings.Repeat("a", 40)
	for name, out := range map[string]string{
		"cut inside a path":   "\x00" + sha + "\x00s\x00\nA\x00",
		"cut before a status": "\x00" + sha + "\x00s\x00\nA\x00f",
		"cut after the sha":   "\x00" + sha + "\x00",
		"not a sha":           "\x00warning\x00s\x00",
		"not a status":        "\x00" + sha + "\x00s\x00\nwhat\x00f\x00",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := newHistDir(t)
			h.fake = func(git.Command) (git.Result, bool) { return git.Result{Stdout: []byte(out)}, true }
			if got, err := h.CommitsBetween(ctx, "b", "h"); err == nil {
				t.Fatalf("no error, got %+v", got)
			}
		})
	}
}
