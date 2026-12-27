package main

import (
	"bytes"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:keeper-checks-docker-error-spike (D-480): in the keeper as `foreman
// keeper` builds it, a docker service whose containers print a burst of
// errors makes the owner hear about it once, with no setting in services.toml,
// and `foreman status` input (the service's checks record) names the problem.
func TestKeeperChecksDockerErrorSpike(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	// The fake docker prints what the test left in $FAKE_LOGS, once.
	docker, err := exec.LookPath("docker")
	if err != nil {
		t.Fatal(err)
	}
	script := strings.Replace(fakeDockerScript, `echo "web-1  | hello logs"`, `[ -f "$FAKE_LOGS" ] && cat "$FAKE_LOGS" && rm -f "$FAKE_LOGS"`, 1)
	testkit.WriteFileMode(t, docker, script, 0o755)
	logs := filepath.Join(t.TempDir(), "logs")
	t.Setenv("FAKE_LOGS", logs)
	step := func() {
		t.Helper()
		dk.clk.Advance(time.Minute)
		dk.poll(t)
	}
	step() // the checks look at the service for the first time
	for range 60 {
		step() // an hour of quiet windows: the history a spike is judged against
	}
	testkit.WriteFile(t, logs, strings.Repeat("web-1  | ERROR upstream refused\n", 25))
	const note = "服务 web 日志中的错误激增：最近 10 分钟匹配 25 行，过去 24 小时每 10 分钟平均 0.0 行"
	var openedAt time.Time
	for range 12 {
		step()
		if openedAt.IsZero() && strings.Contains(dk.notices.String(), note) {
			openedAt = dk.clk.Now()
		}
	}
	if n := dk.notices.String(); openedAt.IsZero() || strings.Count(n, note) != 1 {
		t.Fatalf("want the spike notice exactly once in:\n%s", n)
	}
	want := "；检查问题：最近 10 分钟匹配 25 行错误日志（自 " + openedAt.Local().Format("01-02 15:04") + "）"
	if got := supervise.CheckText(filepath.Join(dk.home, "services", "web")); got != want {
		t.Fatalf("status text %q, want %q", got, want)
	}
}

// test:config-check-validates-check-table (D-480): `foreman config check
// --services` judges the [services.<name>.check] table with the keeper's own
// loader.
func TestConfigCheckValidatesCheckTable(t *testing.T) {
	home := keeperHome(t, appService)
	t.Setenv("FOREMAN_HOME", home)
	var out, errb bytes.Buffer
	good := appService + "\n[services.web.check]\noff = [\"error_spike\"]\nquiet_after = \"30m\"\n"
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, good)}, &out, &errb); code != 0 {
		t.Fatalf("valid check table: exit %d %q", code, errb.String())
	}
	bad := appService + "\n[services.web.check]\noff = [\"bogus\"]\n"
	errb.Reset()
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, bad)}, &out, &errb); code == 0 || !strings.Contains(errb.String(), `check.off "bogus" is not one of health_fail, error_spike, disk_growth, quiet`) {
		t.Fatalf("bad check table: exit %d %q", code, errb.String())
	}
}

// D-650: a service whose health port is unusable would stop every local_bind
// sandbox, so config check reports it by name; a worker without any port is fine.
func TestConfigCheckNamesServiceWithUnusablePort(t *testing.T) {
	t.Setenv("FOREMAN_HOME", keeperHome(t, appService))
	var out, errb bytes.Buffer
	worker := appService + "\n[services.jobs]\nway = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/jobs\"]\n"
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, worker)}, &out, &errb); code != 0 {
		t.Fatalf("worker without a port: exit %d %q", code, errb.String())
	}
	bad := worker + "health = \"http://127.0.0.1:99999/healthz\"\n"
	errb.Reset()
	if code := run([]string{"config", "check", "--services", clitest.WriteResult(t, bad)}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "service jobs: health:") {
		t.Fatalf("unusable port: exit %d %q", code, errb.String())
	}
}
