package loop

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
)

// test:prod-hooks-wired-in-app (D-335 PR-12, PR-13, PR-15): the hooks the
// daemon mounts run a log call against a real log file, mask the token foreman
// itself holds, write one audit row in work.db, and record the leak in
// notify_queue as a prod_leak notice (kind never pushed to Telegram, D-290).
func TestProdHooksWiredInApp(t *testing.T) {
	t.Parallel()
	own := "own-github-token-" + "0123456789abcdef"
	w := newCIWorldTuned(t, noSeed, func(cfg *app.Config) { cfg.GitHubToken = own })
	logPath := filepath.Join(t.TempDir(), "api.log")
	if err := os.WriteFile(logPath, []byte("boot ok\nleaked "+own+" here\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := &schema.Project{Services: []schema.Service{{Name: "api", LogPath: logPath}}, Prod: schema.Prod{LinesMax: 50}}
	hooks := w.App.ProdHooks(w.Cfg, func(name string) (*schema.Project, bool) { return proj, name == "p" })
	if hooks == nil || hooks.Do == nil {
		t.Fatal("ProdHooks returned no Do")
	}
	out, err := hooks.Do(context.Background(), server.ProdRequest{Project: "p", Tool: "log", Target: "api", As: "ann"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, own) || !strings.Contains(out, "boot ok") || !strings.Contains(out, "[REDACTED:own-secret]") {
		t.Errorf("output not masked as required:\n%s", out)
	}
	var n int
	var caller, result string
	Query(t, w.App, `SELECT count(*), COALESCE(max(caller), ''), COALESCE(max(result), '') FROM prod_audit WHERE project = 'p' AND tool = 'log'`, &n, &caller, &result)
	if n != 1 || caller != "window:ann" || result != "ok" {
		t.Errorf("audit rows = %d caller %q result %q", n, caller, result)
	}
	var notices int
	var subject string
	Query(t, w.App, `SELECT count(*), COALESCE(max(subject), '') FROM notify_queue WHERE kind = 'prod_leak'`, &notices, &subject)
	if notices != 1 || !strings.HasPrefix(subject, "prod-leak/p/api/") {
		t.Errorf("prod_leak notices = %d subject %q", notices, subject)
	}
}

// test:prod-log-docker-service-end-to-end (D-432): the hooks the daemon mounts
// read a docker-way service through the configured exec runner, mask the token
// foreman holds and write one audit row; no docker is needed.
func TestProdLogDockerServiceEndToEnd(t *testing.T) {
	t.Parallel()
	own := "own-github-token-" + "0123456789abcdef"
	var argv []string
	w := newCIWorldTuned(t, noSeed, func(cfg *app.Config) {
		cfg.GitHubToken = own
		cfg.DockerExec = func(_ context.Context, name string, args ...string) ([]byte, error) {
			argv = append([]string{name}, args...)
			return []byte("kavita up\nleaked " + own + " here\n"), nil
		}
	})
	proj := &schema.Project{Services: []schema.Service{{Name: "kavita", Container: "kavita-1"}}, Prod: schema.Prod{LinesMax: 50}}
	hooks := w.App.ProdHooks(w.Cfg, func(name string) (*schema.Project, bool) { return proj, name == "p" })
	out, err := hooks.Do(context.Background(), server.ProdRequest{Project: "p", Tool: "log", Target: "kavita", As: "ann", Tail: 20})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(argv, " ") != "docker logs --tail 20 kavita-1" {
		t.Errorf("argv = %q", argv)
	}
	if strings.Contains(out, own) || !strings.Contains(out, "kavita up") || !strings.Contains(out, "[REDACTED:own-secret]") {
		t.Errorf("output not masked as required:\n%s", out)
	}
	var n int
	var target, result string
	Query(t, w.App, `SELECT count(*), COALESCE(max(target), ''), COALESCE(max(result), '') FROM prod_audit WHERE project = 'p' AND tool = 'log'`, &n, &target, &result)
	if n != 1 || target != "kavita" || result != "ok" {
		t.Errorf("audit rows = %d target %q result %q", n, target, result)
	}
}

// test:prod-session-denies-secret-dirs (PR-11): the sandbox policy of a model
// session denies read and write on secrets_dir and every dsn_from.dir, so a
// session cannot open the credentials foremand uses for foreman prod.
func TestProdSessionDeniesSecretDirs(t *testing.T) {
	t.Parallel()
	home, sec := t.TempDir(), t.TempDir()
	cfg := app.Config{Home: home, Project: "p", Path: "/usr/bin", ProdSecretDirs: []string{sec}}
	in := app.SessionPolicy(cfg, filepath.Join(home, "projects", "p", "integrate"), filepath.Join(home, "projects", "p", "repo.git"), "main")
	for name, list := range map[string][]string{"DenyRead": in.DenyRead, "DenyWrite": in.DenyWrite} {
		found := false
		for _, d := range list {
			found = found || d == sec
		}
		if !found {
			t.Errorf("%s %v does not list the secrets directory %s", name, list, sec)
		}
	}
}
