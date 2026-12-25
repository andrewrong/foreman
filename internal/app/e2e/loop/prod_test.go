package loop

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:prod-hooks-wired-in-app (D-335 PR-12, PR-13, PR-15): the hooks the
// daemon mounts run a log call against a real log file, mask the token foreman
// itself holds, write one audit row in work.db, and record the leak in
// notify_queue as a prod_leak notice (kind never pushed to Telegram, D-290).
func TestProdHooksWiredInApp(t *testing.T) {
	t.Parallel()
	own := "own-github-token-" + "0123456789abcdef"
	w := NewCIWorldTuned(t, NoSeed, func(cfg *app.Config) { cfg.GitHubToken = own })
	logPath := filepath.Join(t.TempDir(), "api.log")
	testkit.WriteFile(t, logPath, "boot ok\nleaked "+own+" here\n")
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
	w := NewCIWorldTuned(t, NoSeed, func(cfg *app.Config) {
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

// test:prod-log-keeper-services-end-to-end (D-473): with a real services.toml in
// the home, the hooks the daemon mounts read a host service whose project toml
// has no log_path and an external service that belongs to no project (as
// project "keeper"), from the file keeper writes, each with one audit row.
func TestProdLogKeeperServicesEndToEnd(t *testing.T) {
	t.Parallel()
	w := NewCIWorldTuned(t, NoSeed, nil)
	svcDir := filepath.Join(t.TempDir(), "svc")
	testkit.WriteFile(t, filepath.Join(w.Cfg.Home, "config", "services.toml"), `
[services.worker]
way = "host"
repo = "o/p"
dir = "`+svcDir+`/worker"
build = ["true"]
artifacts = ["bin"]
run = ["./bin"]

[services.ollama]
way = "external"
dir = "`+svcDir+`/ollama"
run = ["ollama", "serve"]
`)
	testkit.WriteFile(t, filepath.Join(svcDir, "worker", "logs", "worker.log"), "worker boot\nworker ready\n")
	testkit.WriteFile(t, filepath.Join(svcDir, "ollama", "logs", "ollama.log"), "ollama listening\n")
	proj := &schema.Project{GitHubRepo: "o/p", Services: []schema.Service{{Name: "worker"}}, Prod: schema.Prod{LinesMax: 50}}
	hooks := w.App.ProdHooks(w.Cfg, func(name string) (*schema.Project, bool) { return proj, name == "p" })
	for _, c := range []struct{ project, target, want string }{{"p", "worker", "worker ready"}, {"keeper", "ollama", "ollama listening"}} {
		out, err := hooks.Do(context.Background(), server.ProdRequest{Project: c.project, Tool: "log", Target: c.target, As: "ann"})
		if err != nil || !strings.Contains(out, c.want) {
			t.Errorf("%s/%s: %q, %v", c.project, c.target, out, err)
		}
		var n int
		Query(t, w.App, `SELECT count(*) FROM prod_audit WHERE project = '`+c.project+`' AND tool = 'log' AND target = '`+c.target+`' AND result = 'ok'`, &n)
		if n != 1 {
			t.Errorf("%s/%s: %d audit rows", c.project, c.target, n)
		}
	}
	if _, err := hooks.Do(context.Background(), server.ProdRequest{Project: "p", Tool: "log", Target: "ollama", As: "ann"}); err == nil {
		t.Error("project p read the external service, which belongs to no project")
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

// test:prod-shot-hooks-wired-in-app (D-503): through the hooks the daemon
// mounts, a shot of a registered loopback target reaches the broker, and with
// no browser at the configured path the call fails with the install hint and
// leaves one error row in work.db's prod_audit. A path outside the target's
// base is refused and audited before any browser is looked for.
func TestProdShotHooksWiredInApp(t *testing.T) {
	t.Parallel()
	w := NewCIWorldTuned(t, NoSeed, func(cfg *app.Config) { cfg.BrowserPath = filepath.Join(t.TempDir(), "no-such-browser") })
	proj := &schema.Project{
		Prod: schema.Prod{HTTPAllow: []schema.HTTPAllow{{Name: "web", URL: "http://127.0.0.1:9/"}}},
	}
	hooks := w.App.ProdHooks(w.Cfg, func(name string) (*schema.Project, bool) { return proj, name == "p" })
	_, err := hooks.Do(context.Background(), server.ProdRequest{Project: "p", Tool: "shot", Target: "web", Path: "/a", Width: 390, As: "ann"})
	if err == nil || !strings.Contains(err.Error(), "FOREMAN_BROWSER") {
		t.Fatalf("shot without a browser: %v", err)
	}
	if _, err := hooks.Do(context.Background(), server.ProdRequest{Project: "p", Tool: "shot", Target: "web", Path: "/a/../b", As: "ann"}); err == nil || !strings.Contains(err.Error(), "bad-path") {
		t.Fatalf("a .. path: %v", err)
	}
	var n int
	var results, reasons, digests string
	Query(t, w.App, `SELECT count(*), group_concat(result), group_concat(reason), group_concat(args_digest, ' | ') FROM prod_audit WHERE project = 'p' AND tool = 'shot'`, &n, &results, &reasons, &digests)
	if n != 2 || results != "error,denied" || reasons != "no-browser,bad-path" || !strings.Contains(digests, "width=390") {
		t.Errorf("audit rows = %d results %q reasons %q digests %q", n, results, reasons, digests)
	}
}
