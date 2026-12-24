package keepercmd_test

import (
	"testing"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
)

// TestKeeperDeclaresWebService: the keeper supervises `foreman web` as a
// built-in service next to foreman itself, healthy at /healthz of web.listen
// (default or configured) and built with the same go build as foremand (D-490),
// with no web config needed.
func TestKeeperDeclaresWebService(t *testing.T) {
	t.Parallel()
	home := clitest.KeeperHome(t, "")
	all, err := keepercmd.Services(home)
	if err != nil {
		t.Fatal(err)
	}
	if d := all["foreman-web"]; d == nil || d.Health != "http://127.0.0.1:27741/healthz" {
		t.Fatalf("not declared with no web config, or wrong default health: %+v", d)
	}
	clitest.WriteConfig(t, home, map[string]string{"runtime.toml": clitest.KeeperRuntimeTOML +
		"[web]\nlisten = \"127.0.0.1:9124\"\n"})
	all, err = keepercmd.Services(home)
	if err != nil {
		t.Fatal(err)
	}
	w, self := all["foreman-web"], all["foreman"]
	if w == nil || w.Health != "http://127.0.0.1:9124/healthz" || len(w.Run) != 2 || w.Run[1] != "web" || !w.ShareBuild ||
		len(w.Build) != len(self.Build) || w.Repo != self.Repo {
		t.Fatalf("web service: %+v", w)
	}
}
