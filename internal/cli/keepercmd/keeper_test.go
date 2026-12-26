package keepercmd_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
)

func TestKeeperServicesMustBeProjects(t *testing.T) {
	t.Parallel()
	home := clitest.KeeperHome(t, strings.Replace(clitest.AppService, "acme/foreman", "acme/stranger", 1))
	if _, err := keepercmd.Services(home); err == nil || !strings.Contains(err.Error(), "not a foreman project") {
		t.Fatalf("err = %v", err)
	}
}

func TestKeeperDeployRequestAndStatus(t *testing.T) {
	t.Parallel()
	home := clitest.KeeperHome(t, clitest.AppService)
	if err := keepercmd.RequestDeploy(home, "nope", "", false); err == nil {
		t.Fatal("deploy of an undeclared service was queued")
	}
	if err := keepercmd.RequestDeploy(home, "web", "abc123", false); err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(filepath.Join(home, "keeper", "inbox"))
	if len(ents) != 1 {
		t.Fatalf("inbox: %v", ents)
	}
	got := keepercmd.Status(home, clock.NewFake(time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)))
	for _, want := range []string{"web", "foreman", "未部署"} { // foreman is built in
		if !strings.Contains(got, want) {
			t.Errorf("status lacks %q:\n%s", want, got)
		}
	}
}

// test:keeper-self-declared-over-http (D-140): the built-in foreman service
// takes its health and lifecycle URLs from runtime.toml api.listen like any
// service declares them, and has no busy_check.
func TestKeeperSelfDeclaredOverHttp(t *testing.T) {
	t.Parallel()
	home := clitest.KeeperHome(t, "")
	all, err := keepercmd.Services(home)
	if err != nil {
		t.Fatal(err)
	}
	self := all["foreman"]
	if self == nil || self.Health != "http://127.0.0.1:27740/health" || self.Lifecycle != "http://127.0.0.1:27740/lifecycle" || len(self.BusyCheck) != 0 {
		t.Fatalf("default declaration: %+v", self)
	}
	clitest.WriteConfig(t, home, map[string]string{"runtime.toml": clitest.KeeperRuntimeTOML + "[api]\nlisten = \"127.0.0.1:9123\"\n"})
	all, err = keepercmd.Services(home)
	if err != nil {
		t.Fatal(err)
	}
	if got := all["foreman"].Health; got != "http://127.0.0.1:9123/health" {
		t.Fatalf("health with api.listen set: %s", got)
	}
}

func TestKeeperIsSingleInstance(t *testing.T) {
	t.Parallel()
	home := clitest.KeeperHome(t, clitest.AppService)
	clitest.HoldKeeperLock(t, home)
	var out, errb bytes.Buffer
	if code := keepercmd.Run(context.Background(), home, &out, &errb); code != 1 || !strings.Contains(errb.String(), "keeper.lock") {
		t.Fatalf("second keeper: code %d, stderr %q", code, errb.String())
	}
}
