package e2e

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/ops/window"
	"github.com/andrewrong/foreman/internal/testkit"
)

const checkoutToken = "tok-0123456789abcdef0123456789abcdef" // gitleaks:allow fake test value

// D-647: the daemon's tick fetches a private project's directory with the
// project token, only from the project's own GitHub repository, and the token
// reaches neither the directory's git config nor the status line.
// test:daemon-fetches-private-project-checkout (D-647)
func TestDaemonFetchesPrivateProjectCheckout(t *testing.T) {
	t.Parallel()
	const own = "https://github.com/acme/app.git"
	for _, tc := range []struct {
		name, origin, serverToken, token string
		current                          bool   // the directory reaches the pushed commit
		reason                           string // else: what the status line says
		silent                           bool   // and no credential left the process
	}{
		{name: "private", origin: own, serverToken: checkoutToken, token: checkoutToken, current: true},
		{name: "public, no token", origin: own, current: true, silent: true},
		{name: "public, with token", origin: own, token: checkoutToken, current: true},
		{name: "private, no token", origin: own, serverToken: checkoutToken, reason: "could not read Username", silent: true},
		{name: "token refused", origin: own, serverToken: "another", token: checkoutToken, reason: "git fetch"},
		{name: "another repository", origin: "https://github.com/acme/other.git", serverToken: checkoutToken, token: checkoutToken, reason: "could not read Username", silent: true},
		{name: "another host", origin: "https://git.example.test/acme/app.git", serverToken: checkoutToken, token: checkoutToken, reason: "could not read Username", silent: true},
		{name: "ssh", origin: "git" + "@github.com:acme/app.git", serverToken: checkoutToken, token: checkoutToken, reason: "git fetch", silent: true},
		{name: "no origin", serverToken: checkoutToken, token: checkoutToken, reason: "git fetch", silent: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg, clk := PipelineConfig(t, NewScriptQueue(t), nil)
			cfg.Repo, cfg.GitHubToken = ops.Repo{Owner: "acme", Name: "app"}, tc.token
			a, err := app.Compose(context.Background(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { a.Close() })

			root := t.TempDir()
			srvRoot := filepath.Join(root, "srv")
			bare, pusher, owner := filepath.Join(srvRoot, "acme", "app.git"), filepath.Join(root, "pusher"), filepath.Join(root, "owner")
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

			srv := testkit.NewGitHTTP(t, srvRoot, tc.serverToken)
			srv.Point(t, owner, tc.origin)
			switch tc.name {
			case "ssh":
				testkit.Git(t, owner, "config", "core.sshCommand", "false")
			case "no origin":
				testkit.Git(t, owner, "config", "--remove-section", "remote.origin")
			}
			// The sync reads the project's repository from the configuration files.
			clitest.WriteConfig(t, cfg.Home, map[string]string{
				"runtime.toml": clitest.KeeperRuntimeTOML, "roles.toml": clitest.LeakRolesTOML,
				"projects/" + cfg.Project + ".toml": "repo_path = \"" + owner + "\"\ngithub_repo = \"acme/app\"\ndefault_branch = \"main\"\nl0 = [[\"true\"]]\n",
			})
			testkit.WriteFile(t, filepath.Join(cfg.Home, "windows", "alpha-req", "window.toml"),
				"kind = \"req\"\nproject = \""+cfg.Project+"\"\ncwd = \""+owner+"\"\n")

			clk.Advance(time.Minute)
			a.TickCheckouts(context.Background(), cfg)

			status := strings.Join(window.CheckoutLines(cfg.Home), "\n")
			head := testkit.Git(t, owner, "rev-parse", "HEAD")
			if tc.current && (head != want || status != "") {
				t.Errorf("HEAD %s, want %s; status %q", head, want, status)
			}
			if !tc.current && (head == want || !strings.Contains(status, "项目目录未更新：") || !strings.Contains(status, tc.reason)) {
				t.Errorf("HEAD %s; status %q, want it to say %q", head, status, tc.reason)
			}
			checkCredential(t, owner, status, srv.Credentials(), tc.silent, tc.serverToken != "")
		})
	}
}

// checkCredential fails t when a credential left the process for a case that
// must stay silent, none reached a private server otherwise, or the token is in
// the directory's git config or the status line.
func checkCredential(t *testing.T, dir, status string, sent []string, silent, private bool) {
	t.Helper()
	if silent && len(sent) != 0 {
		t.Errorf("credentials were sent in %d requests", len(sent))
	}
	if !silent && private && len(sent) == 0 {
		t.Errorf("no credential reached the server")
	}
	settings, err := os.ReadFile(filepath.Join(dir, ".git", "config"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{checkoutToken, base64.StdEncoding.EncodeToString([]byte("x-access-token:" + checkoutToken))} {
		if strings.Contains(string(settings), secret) || strings.Contains(status, secret) {
			t.Errorf("the token is in .git/config or the status line:\n%s\n%s", settings, status)
		}
	}
}
