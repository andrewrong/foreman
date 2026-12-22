package window

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// repos is a bare origin, the owner's checkout of a project (what a window's
// cwd is) and a second clone that plays "a requirement merged".
type repos struct {
	origin, owner, pusher string
}

func newRepos(t *testing.T) repos {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return newReposAt(t, root, filepath.Join(root, "owner"))
}

// newReposAt builds the repositories under root with the owner checkout at
// owner, which must not exist yet.
func newReposAt(t *testing.T, root, owner string) repos {
	t.Helper()
	r := repos{origin: filepath.Join(root, "origin.git"), owner: owner, pusher: filepath.Join(root, "pusher")}
	testkit.Git(t, root, "init", "-q", "--bare", "-b", "main", r.origin)
	testkit.Git(t, root, "clone", "-q", r.origin, r.pusher)
	r.push(t, "a.txt", "one\n")
	testkit.Git(t, root, "clone", "-q", r.origin, r.owner)
	return r
}

// push commits one file in the pusher clone and pushes it to origin.
func (r repos) push(t *testing.T, name, body string) string {
	t.Helper()
	testkit.WriteFile(t, filepath.Join(r.pusher, name), body)
	testkit.Git(t, r.pusher, "add", "-A")
	testkit.Git(t, r.pusher, "commit", "-q", "-m", "change "+name)
	testkit.Git(t, r.pusher, "push", "-q", "origin", "HEAD:main")
	return testkit.Git(t, r.pusher, "rev-parse", "HEAD")
}

func (r repos) head(t *testing.T) string { return testkit.Git(t, r.owner, "rev-parse", "HEAD") }

// window registers the owner checkout as a requirement window of a project and
// returns the Env a daemon or launcher would pass.
func (r repos) window(t *testing.T) Env {
	t.Helper()
	home := filepath.Join(filepath.Dir(r.owner), "fh")
	testkit.WriteFile(t, filepath.Join(home, "windows", "alpha-req", "window.toml"),
		"kind = \"req\"\nproject = \"alpha\"\ncwd = \""+r.owner+"\"\n")
	return Env{Home: home}
}

func syncAll(t *testing.T, e Env) []string {
	t.Helper()
	if err := SyncCheckouts(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	return CheckoutLines(e.Home)
}

func wantLine(t *testing.T, lines []string, parts ...string) {
	t.Helper()
	if len(lines) != 1 {
		t.Fatalf("status lines = %q, want exactly one", lines)
	}
	for _, p := range append(parts, "alpha") {
		if !strings.Contains(lines[0], p) {
			t.Errorf("status line %q does not contain %q", lines[0], p)
		}
	}
}

// After a requirement merged, a clean checkout on the default branch is moved
// forward to origin and status says nothing.
// test:checkout-fast-forwards-clean-default-branch (D-565)
func TestCheckoutFastForwardsCleanDefaultBranch(t *testing.T) {
	r := newRepos(t)
	r.push(t, "b.txt", "two\n")
	want := r.push(t, "c.txt", "three\n")
	if lines := syncAll(t, r.window(t)); len(lines) != 0 {
		t.Errorf("status lines after a fast-forward: %q", lines)
	}
	if got := r.head(t); got != want {
		t.Errorf("HEAD = %s, want origin head %s", got, want)
	}
	if b := testkit.ReadFile(t, filepath.Join(r.owner, "c.txt")); b != "three\n" {
		t.Errorf("c.txt = %q", b)
	}
}

// Untracked files that the new commits do not touch do not block the update.
// test:checkout-ignores-harmless-untracked (D-565)
func TestCheckoutIgnoresHarmlessUntracked(t *testing.T) {
	r := newRepos(t)
	testkit.WriteFile(t, filepath.Join(r.owner, "tests", "x.txt"), "mine\n")
	want := r.push(t, "b.txt", "two\n")
	if lines := syncAll(t, r.window(t)); len(lines) != 0 {
		t.Errorf("status lines: %q", lines)
	}
	if got := r.head(t); got != want {
		t.Errorf("HEAD = %s, want %s", got, want)
	}
	if b := testkit.ReadFile(t, filepath.Join(r.owner, "tests", "x.txt")); b != "mine\n" {
		t.Errorf("untracked file changed: %q", b)
	}
}

// A tracked file with uncommitted changes: nothing moves, status shows how far
// behind and why, and once the tree is clean the next check catches up.
// test:checkout-keeps-dirty-tree (D-565)
func TestCheckoutKeepsDirtyTree(t *testing.T) {
	r := newRepos(t)
	e := r.window(t)
	before := r.head(t)
	testkit.WriteFile(t, filepath.Join(r.owner, "a.txt"), "my edit\n")
	want := r.push(t, "b.txt", "two\n")

	wantLine(t, syncAll(t, e), "项目目录落后 1 个提交、未更新：", "未提交")
	if got := r.head(t); got != before {
		t.Errorf("HEAD moved to %s", got)
	}
	if b := testkit.ReadFile(t, filepath.Join(r.owner, "a.txt")); b != "my edit\n" {
		t.Errorf("a.txt = %q", b)
	}
	if _, err := os.Stat(filepath.Join(r.owner, "b.txt")); err == nil {
		t.Error("b.txt appeared in a dirty tree")
	}
	if n := testkit.Git(t, r.owner, "stash", "list"); n != "" {
		t.Errorf("a stash was made: %q", n)
	}

	testkit.Git(t, r.owner, "checkout", "--", "a.txt")
	if lines := syncAll(t, e); len(lines) != 0 {
		t.Errorf("status lines after the tree is clean: %q", lines)
	}
	if got := r.head(t); got != want {
		t.Errorf("HEAD = %s, want %s once clean", got, want)
	}
}

// An untracked file that the new commits would overwrite blocks the update and
// stays as it is.
// test:checkout-keeps-conflicting-untracked (D-565)
func TestCheckoutKeepsConflictingUntracked(t *testing.T) {
	r := newRepos(t)
	before := r.head(t)
	testkit.WriteFile(t, filepath.Join(r.owner, "b.txt"), "owner's own\n")
	r.push(t, "b.txt", "from origin\n")

	wantLine(t, syncAll(t, r.window(t)), "项目目录落后 1 个提交、未更新：", "未跟踪")
	if got := r.head(t); got != before {
		t.Errorf("HEAD moved to %s", got)
	}
	if b := testkit.ReadFile(t, filepath.Join(r.owner, "b.txt")); b != "owner's own\n" {
		t.Errorf("b.txt = %q", b)
	}
}

// A checkout on another branch is left on it.
// test:checkout-keeps-other-branch (D-565)
func TestCheckoutKeepsOtherBranch(t *testing.T) {
	r := newRepos(t)
	testkit.Git(t, r.owner, "checkout", "-q", "-b", "feat")
	before := r.head(t)
	r.push(t, "b.txt", "two\n")

	wantLine(t, syncAll(t, r.window(t)), "项目目录落后 1 个提交、未更新：", "feat", "main")
	if got := testkit.Git(t, r.owner, "rev-parse", "--abbrev-ref", "HEAD"); got != "feat" {
		t.Errorf("branch = %s", got)
	}
	if got := r.head(t); got != before {
		t.Errorf("HEAD moved to %s", got)
	}
}

// Local commits that origin does not have: no merge, no reset.
// test:checkout-keeps-diverged-history (D-565)
func TestCheckoutKeepsDivergedHistory(t *testing.T) {
	r := newRepos(t)
	testkit.WriteFile(t, filepath.Join(r.owner, "local.txt"), "x\n")
	testkit.Git(t, r.owner, "add", "-A")
	testkit.Git(t, r.owner, "commit", "-q", "-m", "local")
	before := r.head(t)
	r.push(t, "b.txt", "two\n")

	wantLine(t, syncAll(t, r.window(t)), "项目目录落后 1 个提交、未更新：", "本地")
	if got := r.head(t); got != before {
		t.Errorf("HEAD moved to %s", got)
	}
}

// An origin that cannot be reached leaves the checkout alone and says so.
// test:checkout-fetch-failure-is-reported (D-565)
func TestCheckoutFetchFailureIsReported(t *testing.T) {
	r := newRepos(t)
	e := r.window(t)
	before := r.head(t)
	if err := os.RemoveAll(r.origin); err != nil {
		t.Fatal(err)
	}
	wantLine(t, syncAll(t, e), "项目目录未更新：", "fetch")
	if got := r.head(t); got != before {
		t.Errorf("HEAD moved to %s", got)
	}
}

// A window whose directory is not a repository is reported, not fatal, and
// other windows are still looked at.
// test:checkout-not-a-repository (D-565)
func TestCheckoutNotARepository(t *testing.T) {
	r := newRepos(t)
	e := r.window(t)
	plain := filepath.Join(filepath.Dir(r.owner), "plain")
	testkit.WriteFile(t, filepath.Join(plain, "x"), "x")
	testkit.WriteFile(t, filepath.Join(e.Home, "windows", "beta-req", "window.toml"),
		"kind = \"req\"\nproject = \"beta\"\ncwd = \""+plain+"\"\n")
	want := r.push(t, "b.txt", "two\n")
	lines := syncAll(t, e)
	if len(lines) != 1 || !strings.Contains(lines[0], "beta") || !strings.Contains(lines[0], "不是 git 仓库") {
		t.Errorf("status lines: %q", lines)
	}
	if got := r.head(t); got != want {
		t.Errorf("the repository window was not updated: HEAD %s, want %s", got, want)
	}
}

// Opening a window checks its directory once, by the same rule, before the
// session starts.
// test:window-open-updates-checkout (D-565)
func TestWindowOpenUpdatesCheckout(t *testing.T) {
	r := newRig(t)
	if err := os.RemoveAll(r.cwd); err != nil {
		t.Fatal(err)
	}
	rp := newReposAt(t, filepath.Dir(r.cwd), r.cwd)
	want := rp.push(t, "b.txt", "two\n")

	r.ok("add", "p0-one")
	r.ok("_exec", "p0-one")
	if got := testkit.Git(t, r.cwd, "rev-parse", "HEAD"); got != want {
		t.Errorf("window cwd HEAD = %s after opening, want %s", got, want)
	}
	if r.argv == nil {
		t.Error("the session did not start")
	}
}

// test:checkout-records-concurrent (D-571): windows opening at the same time
// each merge their record into checkouts.json; none of the updates is lost and
// the file stays whole.
func TestCheckoutRecordsConcurrent(t *testing.T) {
	e := Env{Home: filepath.Join(t.TempDir(), "fh")}
	const n = 24
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := range n {
		dir := filepath.Join(t.TempDir(), "p"+strconv.Itoa(i)) // not a repository: one record each
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			syncWindowCheckout(context.Background(), e, Window{Project: "proj" + strconv.Itoa(i), Cwd: dir})
		}()
	}
	close(start)
	wg.Wait()
	if got := len(CheckoutLines(e.Home)); got != n {
		t.Errorf("status lines = %d, want %d: concurrent window starts lost records", got, n)
	}
}
