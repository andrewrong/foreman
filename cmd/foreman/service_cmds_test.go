package main

import (
	"bytes"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/cli/opscmd"
	"github.com/andrewrong/foreman/internal/clock"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/testkit"
)

// runCLI runs `foreman <args>` against dk's home and returns its exit code and output.
func (dk *dockerKeeper) runCLI(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	t.Setenv("FOREMAN_HOME", dk.home)
	var out, errb bytes.Buffer
	code = run(args, &out, &errb)
	return code, out.String(), errb.String()
}

// logs runs `foreman logs <name> flags...` with the keeper's fake clock, so
// --since counts back from the fake now, and returns stdout.
func (dk *dockerKeeper) logs(t *testing.T, name string, flags ...string) string {
	t.Helper()
	t.Setenv("FOREMAN_HOME", dk.home)
	var out, errb bytes.Buffer
	if code := opscmd.LogsAt(dk.clk, append([]string{name}, flags...), &out, &errb); code != 0 {
		t.Fatalf("foreman logs %s %v: exit %d %q", name, flags, code, errb.String())
	}
	return out.String()
}

// mustCLI is runCLI for a command that must succeed, followed by one keeper round.
func (dk *dockerKeeper) mustCLI(t *testing.T, args ...string) {
	t.Helper()
	if code, _, errb := dk.runCLI(t, args...); code != 0 {
		t.Fatalf("foreman %v: exit %d %q", args, code, errb)
	}
	dk.poll(t)
}

// test:docker-stop-start-through-cli (D-478): `foreman stop web` makes the keeper
// run docker compose stop for the project and remember the stop: status shows
// "已停止（owner 停止）", and the container watch of later polls sends no alert
// about the missing containers. `foreman start web` removes the stop and brings
// the project up on the current release again, with no recovery notice.
func TestDockerStopStartThroughCli(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	dk.notices.Reset()
	dk.mustCLI(t, "stop", "web")
	if calls := strings.Join(dk.composeCalls(), "\n"); !strings.Contains(calls, "-p web --project-directory") || !strings.Contains(calls, " stop") {
		t.Fatalf("no docker compose stop:\n%s", calls)
	}
	if st := keepercmd.Status(dk.home, clock.Real()); !strings.Contains(st, "已停止（owner 停止）") {
		t.Fatalf("status after stop:\n%s", st)
	}
	for range 3 {
		dk.clk.Advance(dockerway.DefaultWatchEvery)
		dk.poll(t)
	}
	if n := dk.notices.String(); strings.Contains(n, "docker 容器") || strings.Contains(n, "已恢复运行") {
		t.Fatalf("the watch alerted about an owner stop:\n%s", n)
	}
	if st := keepercmd.Status(dk.home, clock.Real()); !strings.Contains(st, "已停止（owner 停止）") {
		t.Fatalf("status after the watch:\n%s", st)
	}
	dk.mustCLI(t, "start", "web")
	if calls := dk.composeCalls(); !strings.Contains(calls[len(calls)-1], "up -d --no-build") {
		t.Fatalf("start did not bring the project up:\n%s", strings.Join(calls, "\n"))
	}
	dk.clk.Advance(dockerway.DefaultWatchEvery)
	dk.poll(t)
	if st := keepercmd.Status(dk.home, clock.Real()); strings.Contains(st, "owner 停止") || !strings.Contains(st, "运行中") {
		t.Fatalf("status after start:\n%s", st)
	}
	if n := dk.notices.String(); strings.Contains(n, "恢复运行") || !strings.Contains(n, "已启动") {
		t.Fatalf("notices after start:\n%s", n)
	}
}

// test:docker-restart-through-cli (D-478): `foreman restart web` stops the
// project and brings it up again on the current release; while the owner has
// stopped the service it is refused with a pointer to foreman start.
func TestDockerRestartThroughCli(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	dk.notices.Reset()
	before := len(dk.composeCalls())
	dk.mustCLI(t, "restart", "web")
	calls := dk.composeCalls()[before:]
	if len(calls) != 2 || !strings.Contains(calls[0], " stop") || !strings.Contains(calls[1], "up -d --no-build") {
		t.Fatalf("restart compose calls: %q", calls)
	}
	if !strings.Contains(dk.notices.String(), "已重启") {
		t.Fatalf("notices: %q", dk.notices.String())
	}
	dk.mustCLI(t, "stop", "web")
	dk.notices.Reset()
	before = len(dk.composeCalls())
	dk.mustCLI(t, "restart", "web")
	if n := dk.notices.String(); len(dk.composeCalls()) != before || !strings.Contains(n, "foreman start web") {
		t.Fatalf("a restart of an owner-stopped service: %q", n)
	}
}

const installService = "\n[services.tool]\nway = \"install\"\nrepo = \"acme/foreman\"\nartifacts = [\"tool\"]\ninstall_dir = \"/opt/tool-bin\"\n"

// test:install-lifecycle-refused (D-478): stop, start and restart of an install
// service, and its logs, are refused in Chinese naming the reason (nothing runs).
func TestInstallLifecycleRefused(t *testing.T) {
	dk := newDockerKeeper(t, dockerService+installService)
	for _, verb := range []string{"stop", "start", "restart"} {
		dk.notices.Reset()
		dk.mustCLI(t, verb, "tool")
		if n := dk.notices.String(); !strings.Contains(n, "安装型服务") || !strings.Contains(n, "没有进程") {
			t.Errorf("%s: notices %q", verb, n)
		}
	}
	t.Setenv("FOREMAN_HOME", dk.home)
	var out, errb bytes.Buffer
	if code := opscmd.LogsAt(dk.clk, []string{"tool"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "服务 tool 是安装型服务，没有进程，也就没有日志") {
		t.Fatalf("logs of an install service: exit %d %q", code, errb.String())
	}
}

// test:logs-command-reads-host-and-external (D-478, D-591): `foreman logs <svc>` prints
// <dir>/logs/<name>.log of a host and of an external service, the newest --tail
// lines, and --since keeps only the lines stamped at or after it. The external
// service logs the way Rust tracing does in colour: an SGR sequence before a
// UTC microsecond stamp; the lines come back as written.
func TestLogsCommandReadsHostAndExternal(t *testing.T) {
	dk := newDockerKeeper(t, dockerService+"\n[services.api]\nway = \"host\"\nrepo = \"acme/foreman\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/api\"]\n[services.ollama]\nway = \"external\"\nrun = [\"ollama\", \"serve\"]\n")
	now := dk.clk.Now().UTC()
	stamp := func(name string, ago time.Duration, msg string) string {
		if name == "ollama" {
			return "\x1b[2m" + now.Add(-ago).Format("2006-01-02T15:04:05.000000Z") + "\x1b[0m \x1b[32m INFO\x1b[0m " + msg + "\n"
		}
		return now.Add(-ago).Format(time.RFC3339) + " " + msg + "\n"
	}
	for _, name := range []string{"api", "ollama"} {
		oldLine, midLine, newLine := stamp(name, 3*time.Hour, "old one"), stamp(name, 30*time.Minute, "new one"), stamp(name, 10*time.Minute, "new two")
		testkit.WriteFileMode(t, filepath.Join(dk.home, "services", name, "logs", name+".log"), oldLine+midLine+newLine, 0o644)
		for flags, want := range map[string]string{"--tail 2": midLine + newLine, "--since 1h": midLine + newLine, "--since 15m": newLine, "": oldLine + midLine + newLine} {
			if out := dk.logs(t, name, strings.Fields(flags)...); out != want {
				t.Errorf("%s %q: %q, want %q", name, flags, out, want)
			}
		}
	}
}

// test:logs-command-docker (D-478): `foreman logs web --tail N --since D` of a
// docker service asks docker compose for the logs of that project (every
// container, no lookup of a container name) with the same bounds and prints them.
func TestLogsCommandDocker(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	out := dk.logs(t, "web", "--tail", "7", "--since", "2h")
	if !strings.Contains(out, "hello logs") {
		t.Fatalf("out %q", out)
	}
	var got string
	for _, l := range dk.composeCalls() {
		if strings.Contains(l, " logs") {
			got = l
		}
	}
	want := " logs --no-color --tail 7 --since " + dk.clk.Now().UTC().Add(-2*time.Hour).Format(time.RFC3339) + " "
	if !strings.Contains(got, want) {
		t.Fatalf("docker compose logs call: %q, want it to contain %q", got, want)
	}
}

// test:logs-command-usage (D-478): a missing name, an undeclared service, a bad
// --tail and a service with no log file are refused with a message and a
// non-zero exit; --since over a log with no stamp says why (D-591).
func TestLogsCommandUsage(t *testing.T) {
	dk := newDockerKeeper(t, dockerService+"\n[services.ollama]\nway = \"external\"\nrun = [\"ollama\", \"serve\"]\n")
	t.Setenv("FOREMAN_HOME", dk.home)
	for _, c := range []struct {
		args []string
		code int
		err  string
	}{
		{nil, 2, "usage: foreman logs <service>"},
		{[]string{"nope"}, 1, "没有声明的服务 nope"},
		{[]string{"ollama", "--tail", "x"}, 2, "usage: foreman logs <service>"},
		{[]string{"ollama"}, 1, "服务 ollama 还没有日志文件"},
	} {
		var out, errb bytes.Buffer
		if code := opscmd.LogsAt(dk.clk, c.args, &out, &errb); code != c.code || !strings.Contains(errb.String(), c.err) {
			t.Errorf("%v: exit %d %q, want exit %d containing %q", c.args, code, errb.String(), c.code, c.err)
		}
	}
	testkit.WriteFileMode(t, filepath.Join(dk.home, "services", "ollama", "logs", "ollama.log"), "plain line\n", 0o644)
	var out, errb bytes.Buffer
	if code := opscmd.LogsAt(dk.clk, []string{"ollama", "--since", "1h"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "服务 ollama 的日志读取失败：") || !strings.Contains(errb.String(), "no line of the log starts with one") {
		t.Errorf("--since over a stampless log: exit %d %q", code, errb.String())
	}
}
