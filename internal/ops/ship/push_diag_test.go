package ship

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repoToolsHook returns an absolute path inside the repository's tools/hooks.
func repoToolsHook(name string) string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "tools", "hooks", name)
}

// installPrePush writes a pre-push hook into the fixture work repository.
func installPrePush(t *testing.T, r *rig, script string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.work.Dir, ".git", "hooks", "pre-push"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// prepushRunner mimics pre-commit at the pre-push stage: it sets the
// PRE_COMMIT_* variables from the refs git feeds the hook and runs the repo's
// own prepush-scan.sh and prepush-ci-gate.sh.
func prepushRunner() string {
	scan, gate := repoToolsHook("prepush-scan.sh"), repoToolsHook("prepush-ci-gate.sh")
	return "#!/bin/sh\nremote_url=$2\n" +
		"while read lref lsha rref rsha; do\n" +
		"  export PRE_COMMIT_TO_REF=$lsha PRE_COMMIT_REMOTE_BRANCH=$rref PRE_COMMIT_REMOTE_URL=$remote_url\n" +
		"  if [ \"$rsha\" = 0000000000000000000000000000000000000000 ]; then export PRE_COMMIT_FROM_REF=; else export PRE_COMMIT_FROM_REF=$rsha; fi\n" +
		"  bash " + scan + " || exit 1\n" +
		"  bash " + gate + " || exit 1\n" +
		"done\n"
}

// test:ship-ci-dev-push-passes-pre-push-hook (D-466): the merge commits the Go
// ship makes carry the operator's identity (as in the shell ship), so the
// repository's real pre-push privacy scan lets the ci/dev push through.
func TestShipCiDevPushPassesPrePushHook(t *testing.T) {
	r := newRig(t)
	r.work.Env = []string{"GIT_AUTHOR_NAME=o", "GIT_AUTHOR_EMAIL=o@users.noreply.github.com",
		"GIT_COMMITTER_NAME=o", "GIT_COMMITTER_EMAIL=o@users.noreply.github.com"}
	r.taskBranch(t, "task/t", "t.txt", "t\n")
	r.taskBranch(t, "task/u", "u.txt", "u\n")
	opCfg := filepath.Join(t.TempDir(), "operator.gitconfig")
	cfg := "[user]\n\tname = operator\n\temail = operator@users.noreply.github.com\n"
	if err := os.WriteFile(opCfg, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", opCfg)
	t.Setenv("FOREMAN_GITHUB_API", "http://127.0.0.1:1") // only the ci/dev push is under test
	installPrePush(t, r, prepushRunner())
	r.Ship.Git.Env = nil // production: no identity is injected
	r.NoDeploy = true
	r.green(t)
	r.run(t, "task/t", "task/u")
	if !r.hasRef(r.remote, "refs/heads/ci/dev") {
		t.Fatalf("ci/dev was not pushed:\n%s", r.out)
	}
	if strings.Contains(r.out.String(), "push ci/dev failed") {
		t.Errorf("ci/dev push failed:\n%s", r.out)
	}
}

// test:ship-push-failure-reports-hook-output (D-466): a refused push reports
// everything the hook printed on stdout and stderr, not only git's last line.
func TestShipPushFailureReportsHookOutput(t *testing.T) {
	r := newRig(t)
	r.taskBranch(t, "task/t", "t.txt", "t\n")
	installPrePush(t, r, "#!/bin/sh\necho hook-out-line-1\necho hook-err-line-1 >&2\necho hook-out-line-2\necho hook-err-line-2 >&2\nexit 1\n")
	r.NoDeploy = true
	r.green(t)
	if code := r.run(t, "task/t"); code == 0 {
		t.Fatalf("a refused push must fail the ship:\n%s", r.out)
	}
	for _, want := range []string{"hook-out-line-1", "hook-err-line-1", "hook-out-line-2", "hook-err-line-2"} {
		if !strings.Contains(r.out.String(), want) {
			t.Errorf("ship output lacks %q:\n%s", want, r.out)
		}
	}
}
