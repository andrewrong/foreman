package deploy

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// fetchRig makes a stand-in for the installed foreman binary: a script that
// logs its argv and environment and then does the fetch against the rig's
// local repository, and a `git` shim first on PATH that logs the subcommands
// the keeper itself runs (the script calls the real git by absolute path).
type fetchRig struct {
	*rig
	calls  string // log of the foreman stand-in
	gitLog string // log of keeper git subcommands
	bin    string
}

func newFetchRig(t *testing.T) *fetchRig {
	t.Helper()
	r := newRig(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Skip("no git")
	}
	base := t.TempDir()
	f := &fetchRig{rig: r, calls: filepath.Join(base, "calls"), gitLog: filepath.Join(base, "gitlog"), bin: filepath.Join(base, "foreman")}
	script := "#!/bin/sh\necho \"$*\" >> " + f.calls + "\nenv | sort >> " + f.calls + "\n" +
		"dir=$5\nif [ -d \"$dir/.git\" ]; then " + realGit + " -C \"$dir\" fetch -q --prune --tags origin; " +
		"else mkdir -p \"$(dirname \"$dir\")\" && " + realGit + " clone -q --no-checkout " + r.remote + " \"$dir\"; fi\n"
	shim := "#!/bin/sh\necho \"$*\" >> " + f.gitLog + "\nexec " + realGit + " \"$@\"\n"
	shimDir := filepath.Join(base, "shim")
	for p, body := range map[string]string{f.bin: script, filepath.Join(shimDir, "git"): shim} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	r.dep.Fetch = SourceFetchBin(r.home, f.bin)
	return f
}

func read(p string) string {
	b, _ := os.ReadFile(p)
	return string(b)
}

// test:keeper-fetches-through-source-command (D-332): a deploy and a status
// refresh get the source through `foreman source fetch <repo> --dir <build
// dir>` run with FOREMAN_HOME, and the keeper runs no network git itself:
// every git subcommand it does run is local.
func TestKeeperFetchesThroughSourceCommand(t *testing.T) {
	f := newFetchRig(t)
	s := f.service("svc", nil)
	ctx := context.Background()
	sha := f.commit("ok")
	if res := one(t, f.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK || res.To != sha {
		t.Fatalf("deploy: %+v", res)
	}
	ws := filepath.Join(f.home, "keeper", "build", "acme", "app")
	want := "source fetch acme/app --dir " + ws
	calls := read(f.calls)
	if !strings.Contains(calls, want+"\n") || !strings.Contains(calls, "\nFOREMAN_HOME="+f.home+"\n") {
		t.Fatalf("the fetch command was not run as %q with FOREMAN_HOME:\n%s", want, calls)
	}
	n := strings.Count(calls, want)
	f.commit("ok", "second.txt")
	f.dep.Refresh(ctx, "acme/app")
	if got := strings.Count(read(f.calls), want); got != n+1 {
		t.Errorf("Refresh ran the fetch command %d times, want 1", got-n)
	}
	if read(f.gitLog) == "" {
		t.Fatal("the git shim saw no local git at all: the check is not wired")
	}
	for _, line := range strings.Split(strings.TrimSpace(read(f.gitLog)), "\n") {
		for _, net := range []string{"clone", "fetch", "ls-remote", "pull", "push", "set-head"} {
			if strings.Contains(" "+line+" ", " "+net+" ") {
				t.Errorf("the keeper ran network git itself: git %s", line)
			}
		}
	}
}

// A failing fetch command fails the deploy before anything is built, and the
// tail of its output reaches the result.
func TestKeeperFetchFailureFailsTheDeploy(t *testing.T) {
	f := newFetchRig(t)
	s := f.service("svc", nil)
	f.commit("ok")
	if err := os.WriteFile(f.bin, []byte("#!/bin/sh\necho 'fatal: rejected' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	res := one(t, f.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result != ResultFailed || !strings.Contains(res.Detail, "rejected") || f.builds() != 0 {
		t.Fatalf("result %+v, builds %d", res, f.builds())
	}
}

// test:keeper-fetch-never-opens-secrets (D-332): the keeper hands the command
// only FOREMAN_HOME. With a secrets directory under the home that nobody can
// open, the deploy still fetches (the keeper never opened it) and the
// command's environment carries no path into it.
func TestKeeperFetchNeverOpensSecrets(t *testing.T) {
	f := newFetchRig(t)
	secrets := filepath.Join(f.home, "secrets")
	if err := os.MkdirAll(secrets, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(secrets, "foreman.github.token"), []byte("SECRET-CONTENT-0123456789abcdef0123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(secrets, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(secrets, 0o700) })
	s := f.service("svc", nil)
	f.commit("ok")
	if res := one(t, f.dep.Deploy(context.Background(), []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("deploy with an unreadable secrets dir: %+v", res)
	}
	calls := read(f.calls)
	if strings.Contains(calls, "SECRET-CONTENT") || strings.Contains(calls, secrets) {
		t.Errorf("the command's environment carries secrets:\n%s", calls)
	}
}
