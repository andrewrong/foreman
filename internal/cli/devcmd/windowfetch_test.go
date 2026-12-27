package devcmd_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/devcmd"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/testkit"
)

// D-647: opening a requirement window fetches a private project's directory
// with the github token, as the production Env wires it.
// test:window-start-fetches-private-project-checkout (D-647)
func TestWindowStartFetchesPrivateProjectCheckout(t *testing.T) {
	home := clitest.ShortHome(t)
	secretsDir := filepath.Join(home, "secrets")
	testkit.WriteFile(t, filepath.Join(secretsDir, "foreman.github.token"), sourceToken+"\n")
	root := t.TempDir()
	srvRoot := filepath.Join(root, "srv")
	bare, pusher, owner := filepath.Join(srvRoot, "acme", "foreman.git"), filepath.Join(root, "pusher"), filepath.Join(root, "owner")
	clitest.WriteConfig(t, home, map[string]string{
		"runtime.toml":          strings.Replace(clitest.KeeperRuntimeTOML, "/srv/s", secretsDir, 1),
		"roles.toml":            clitest.LeakRolesTOML,
		"projects/foreman.toml": "repo_path = \"" + owner + "\"\ngithub_repo = \"acme/foreman\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n",
	})
	testkit.Git(t, root, "init", "-q", "--bare", "-b", "main", bare)
	testkit.Git(t, root, "clone", "-q", bare, pusher)
	push := func(msg string) string {
		sha := testkit.CommitAll(t, pusher, msg)
		testkit.Git(t, pusher, "push", "-q", "origin", "HEAD:main")
		return sha
	}
	push("one")
	testkit.Git(t, root, "clone", "-q", bare, owner)
	want := push("two")
	testkit.NewGitHTTP(t, srvRoot, sourceToken).Point(t, owner, "https://github.com/acme/foreman.git")
	testkit.WriteFile(t, filepath.Join(home, "windows", "alpha-req", "window.toml"),
		"kind = \"req\"\nproject = \"foreman\"\ncwd = \""+owner+"\"\n")

	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("HERDR_PANE_ID", "")
	env, err := devcmd.WindowEnv(io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	// The process boundary that would start claude is stubbed; the fetch is not.
	env.UserHome, env.TmpRoot = t.TempDir(), home
	env.Notes = func() (string, error) { return "", nil }
	env.LookPath = func(string) (string, error) { return "/usr/bin/true", nil }
	env.Output = func(string, ...string) ([]byte, error) { return []byte("[]"), nil }
	env.Start = func(string, []string, []string, string) error { return nil }
	env.Exec = func(string, []string, []string, string) error { return nil }
	var errOut strings.Builder
	env.Stderr = &errOut
	if code := window.Main([]string{"_exec", "alpha-req"}, env); code != 0 {
		t.Fatalf("_exec: exit %d: %s", code, errOut.String())
	}

	if got := testkit.Git(t, owner, "rev-parse", "HEAD"); got != want {
		t.Errorf("HEAD %s, want %s; status %q", got, want, window.CheckoutLines(home))
	}
	settings, err := os.ReadFile(filepath.Join(owner, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(settings), sourceToken) {
		t.Errorf("token in .git/config:\n%s", settings)
	}
}
