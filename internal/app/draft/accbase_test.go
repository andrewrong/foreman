package draft

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/app/rehearse"
)

// accGit runs git in dir with a fixed identity.
func accGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	c := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.invalid"}, args...)...)
	c.Dir = dir
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func accWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const miseGo = "[tools]\ngo = \"1.27.1\"\n"

// staleRepo is a project working copy whose local base branch is behind what
// the remote has: local dev/v1 has no mise.toml, refs/remotes/origin/dev/v1
// (what the last fetch brought) has it. It is the pairfob case of 2026-12-14.
func staleRepo(t *testing.T) string {
	t.Helper()
	repo := t.TempDir()
	accGit(t, repo, "init", "-q", "-b", "dev/v1")
	accWrite(t, repo, "main.go", "package x\n")
	accGit(t, repo, "add", ".")
	accGit(t, repo, "commit", "-q", "-m", "base")
	accWrite(t, repo, "mise.toml", miseGo)
	accGit(t, repo, "add", ".")
	accGit(t, repo, "commit", "-q", "-m", "add mise.toml")
	accGit(t, repo, "update-ref", "refs/remotes/origin/dev/v1", "HEAD")
	accGit(t, repo, "reset", "-q", "--hard", "HEAD~1")
	return repo
}

func realCheckoutFake(t *testing.T, repo string) *accFake {
	t.Helper()
	f := newAccFake(t)
	f.acc.Checkout = rehearse.DefaultAcc().Checkout
	wiringHome(t, "repo_path = \""+repo+"\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"dev/v1\"\nl0 = [[\"true\"]]\n")
	return f
}

// test:draft-check-acceptance-fresh-base (D-424): the owner's working copy is
// often behind its remote; its local base branch then lacks files the remote
// base has (pairfob's mise.toml), and the check reported "no mise.toml" for a
// project that has one. The checkout is of the remote-tracking base the last
// fetch left, so mise.toml is seen and the commands run through mise.
func TestDraftCheckAcceptanceFreshBase(t *testing.T) {
	f := realCheckoutFake(t, staleRepo(t))
	code, out, _ := f.check(t, accDraft(t, "go build ./..."))
	if code != 0 || strings.Contains(out, "no mise.toml") {
		t.Fatalf("code %d; a base branch that has mise.toml must not be reported without it: %q", code, out)
	}
	c, ok := f.callFor("go build ./...")
	if !ok || len(c.argv) < 3 || c.argv[1] != "exec" {
		t.Errorf("the command must run through mise exec: %+v", f.calls)
	}
}

// test:draft-check-acceptance-prefers-mirror (D-424): foremand's mirror of the
// project (<home>/projects/<project>/repo.git) is what the pipeline runs on and
// is kept current from the remote, so the check takes the base from it when it
// is there; the working copy is only the fallback (a window that cannot read it).
func TestDraftCheckAcceptancePrefersMirror(t *testing.T) {
	repo := staleRepo(t)
	accGit(t, repo, "update-ref", "-d", "refs/remotes/origin/dev/v1") // the working copy cannot help
	f := realCheckoutFake(t, repo)
	mirror := filepath.Join(os.Getenv("FOREMAN_HOME"), "projects", "foreman", "repo.git")
	if err := os.MkdirAll(filepath.Dir(mirror), 0o700); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	accGit(t, src, "clone", "-q", repo, "w")
	w := filepath.Join(src, "w")
	accWrite(t, w, "mise.toml", miseGo)
	accGit(t, w, "add", ".")
	accGit(t, w, "commit", "-q", "-m", "add mise.toml")
	accGit(t, w, "clone", "-q", "--bare", w, mirror)
	code, out, _ := f.check(t, accDraft(t, "go build ./..."))
	if code != 0 || strings.Contains(out, "no mise.toml") {
		t.Fatalf("code %d; the mirror's base has mise.toml: %q", code, out)
	}
}

// prepareFake is a checkout of a project with a bun typescript root in pwa/
// (pairfob) whose mise.toml declares node and bun.
func prepareFake(t *testing.T) *accFake {
	t.Helper()
	f := newAccFake(t)
	accWrite(t, f.dir, "mise.toml", "[tools]\nnode = \"24\"\nbun = \"1.4.2\"\n")
	accWrite(t, f.dir, "pwa/package.json", "{}\n")
	accWrite(t, f.dir, "pwa/tsconfig.json", "{}\n")
	accWrite(t, f.dir, "pwa/bun.lock", "{}\n")
	wiringHome(t, plainProjectTOML)
	return f
}

// test:draft-check-acceptance-runs-l0-prepare (D-424): the acceptance stage
// prepares the workspace (the profile's install per root) before its command;
// the check does the same through the same plan, so a pwa test does not fail
// with "Cannot find package" on a checkout nobody installed into. The command
// line has network and no warm store, so the install is the online form.
func TestDraftCheckAcceptanceRunsL0Prepare(t *testing.T) {
	f := prepareFake(t)
	const cmd = "cd pwa && bun test"
	code, out, _ := f.check(t, accDraft(t, cmd))
	if code != 0 {
		t.Fatalf("code %d, stdout %q", code, out)
	}
	if len(f.calls) < 2 {
		t.Fatalf("want the install and then the command, got %+v", f.calls)
	}
	in := f.calls[0]
	if got := strings.Join(in.argv[len(in.argv)-3:], " "); got != "bun install --frozen-lockfile" {
		t.Errorf("first command %q, want the root's install without --offline", in.argv)
	}
	if in.argv[1] != "exec" || in.dir != filepath.Join(f.dir, "pwa") {
		t.Errorf("the install runs through mise in the root: dir %q argv %q", in.dir, in.argv)
	}
	ran := -1
	for i, c := range f.calls {
		if c.argv[len(c.argv)-1] == cmd {
			ran = i
		}
	}
	if ran < 1 {
		t.Errorf("the acceptance command must run after the install: %+v", f.calls)
	}
}

// test:draft-check-acceptance-prepare-failure-reported (D-424): an install that
// fails means the environment could not be built, not that the draft is wrong:
// the check says it could not run, names the install and shows its output, and
// does not run the acceptance commands.
func TestDraftCheckAcceptancePrepareFailureReported(t *testing.T) {
	f := prepareFake(t)
	f.results["--frozen-lockfile"] = accResult{out: "error: lockfile had changes\n", exit: 1}
	code, out, _ := f.check(t, accDraft(t, "cd pwa && bun test"))
	if code != 1 {
		t.Errorf("code %d, want 1; stdout %q", code, out)
	}
	for _, want := range []string{"could not run", "bun install", "lockfile had changes"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q: %q", want, out)
		}
	}
	if _, ran := f.callFor("cd pwa && bun test"); ran {
		t.Errorf("the acceptance command must not run after a failed install")
	}
}
