package repocheck

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// scanRepo is a throwaway repository for tools/hooks/prepush-scan.sh. Every
// GIT_* variable is dropped (a git hook exports GIT_DIR, which would point git
// at the real repository) and global config is disabled.
type scanRepo struct {
	t   *testing.T
	dir string
}

func (r scanRepo) env() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "PRE_COMMIT_") {
			env = append(env, kv)
		}
	}
	return append(env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@users.noreply.github.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@users.noreply.github.com")
}

func (r scanRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir, cmd.Env = r.dir, r.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r scanRepo) commit(file, content string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, file), []byte(content+"\n"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", file)
	r.git("commit", "-q", "-m", "add "+file)
	return r.git("rev-parse", "HEAD")
}

func (r scanRepo) scan(from, to string) (int, string) {
	r.t.Helper()
	cmd := exec.Command("bash", filepath.Join(repoRoot(r.t), "tools/hooks/prepush-scan.sh"))
	cmd.Dir = r.dir
	cmd.Env = append(r.env(), "PRE_COMMIT_FROM_REF="+from, "PRE_COMMIT_TO_REF="+to)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		r.t.Fatalf("run scan: %v", err)
	}
	return ee.ExitCode(), string(out)
}

// TestPrepushScanSkipsKnownCommits is test:prepush-scan-skips-known-commits
// (C-09): pushing a branch to a remote ref that is still behind scans only the
// commits no remote-tracking ref has, not the whole range since that ref.
func TestPrepushScanSkipsKnownCommits(t *testing.T) {
	t.Parallel()
	r := scanRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	root := r.commit("a.txt", "clean")
	// A commit that matches a rule but is already public on another remote branch.
	public := r.commit("rule.txt", "path "+"/Users"+"/someone")
	r.git("update-ref", "refs/remotes/origin/dev", public)
	clean := r.commit("b.txt", "clean again")

	if code, out := r.scan(root, clean); code != 0 {
		t.Fatalf("commit already on a remote was rescanned (exit %d):\n%s", code, out)
	}

	bad := r.commit("c.txt", "path "+"/Volumes"+"/disk")
	code, out := r.scan(root, bad)
	if code == 0 || !strings.Contains(out, "/Volumes") {
		t.Fatalf("new private commit not refused (exit %d):\n%s", code, out)
	}
	if strings.Contains(out, "/Users") {
		t.Fatalf("known commit reported:\n%s", out)
	}
}
