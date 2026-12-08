package loop

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/app"
	. "github.com/andrewrong/foreman/internal/app/e2e/kit"
	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:prod-session-socket-wired-in-app (D-337): the daemon's own hooks answer
// on the socket a session gets: the call is audited as run:<id> whatever name
// the client sends, and the socket file is gone once the session is closed.
func TestProdSessionSocketWiredInApp(t *testing.T) {
	t.Parallel()
	w := newCIWorldTuned(t, noSeed, nil)
	logPath := filepath.Join(t.TempDir(), "api.log")
	if err := os.WriteFile(logPath, []byte("boot ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	proj := &schema.Project{Services: []schema.Service{{Name: "api", LogPath: logPath}}, Prod: schema.Prod{LinesMax: 50}}
	w.App.UseProdHooks(w.App.ProdHooks(w.Cfg, func(name string) (*schema.Project, bool) { return proj, name == "p" }))
	dir, err := os.MkdirTemp("/tmp", "fmr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path, err := w.App.ProdSockets().Open("run-42", dir)
	if err != nil {
		t.Fatal(err)
	}
	out, err := client.Prod(context.Background(), path, server.ProdRequest{Project: "p", Tool: "log", Target: "api", As: "mallory"})
	if err != nil || !strings.Contains(out, "boot ok") {
		t.Fatalf("log over the session socket: %q, %v", out, err)
	}
	var n int
	var caller string
	Query(t, w.App, `SELECT count(*), COALESCE(max(caller), '') FROM prod_audit WHERE project = 'p' AND tool = 'log'`, &n, &caller)
	if n != 1 || caller != "run:run-42" {
		t.Errorf("audit rows = %d caller %q, want one row for run:run-42", n, caller)
	}
	w.App.ProdSockets().Close("run-42")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("socket still there after the session: %v", err)
	}
}

// test:prod-session-policy-allows-session-socket (D-337): with loopback binding
// on, the sandbox policy of a session lists its run directory for unix sockets
// (where prod.sock lives) and nothing of the daemon's: db/foreman.sock stays
// out of reach and denied for writes.
func TestProdSessionPolicyAllowsSessionSocket(t *testing.T) {
	t.Parallel()
	home, err := os.MkdirTemp("/tmp", "fmh")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	cfg := app.Config{Home: home, Project: "p", Path: "/usr/bin", LocalBind: true}
	in := app.SessionPolicy(cfg, filepath.Join(home, "projects", "p", "integrate"), filepath.Join(home, "projects", "p", "repo.git"), "main")
	in.SessionGit.Name, in.SessionGit.Email = "s", "s@users.noreply.example"
	in.RunTmp = filepath.Join(home, "runs", "r1", "tmp")
	in.SessionRepo = filepath.Join(home, "runs", "r1", "repo")
	for _, d := range append([]string{in.RunTmp, in.SessionRepo, in.ProjectCacheDir, filepath.Join(in.MirrorRepo, "objects")}, in.DenyWrite...) {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	pol, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Network struct {
			AllowUnixSockets []string `json:"allowUnixSockets"`
		} `json:"network"`
		Filesystem struct {
			DenyWrite []string `json:"denyWrite"`
		} `json:"filesystem"`
	}
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(st.Network.AllowUnixSockets, pol.RunTmp()) {
		t.Errorf("allowUnixSockets %v lacks the run directory %s", st.Network.AllowUnixSockets, pol.RunTmp())
	}
	realHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(realHome, "db")
	for _, p := range st.Network.AllowUnixSockets {
		if p == realHome || strings.HasPrefix(p, db) || strings.HasPrefix(db, p) {
			t.Errorf("allowUnixSockets lists %s, which reaches the daemon socket", p)
		}
	}
	if !slices.Contains(st.Filesystem.DenyWrite, db) {
		t.Errorf("denyWrite %v lacks the db directory with foreman.sock", st.Filesystem.DenyWrite)
	}
}
