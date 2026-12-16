package deploy

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// external is a no-repo service (D-357) whose program writes what it was
// given (env, cwd) to <dir>/seen and a line to its log, then sleeps.
func (r *rig) external(name string) *services.Service {
	r.t.Helper()
	s := &services.Service{Name: name, Way: "external", Dir: filepath.Join(r.home, "services", name), Boot: true,
		Run: []string{"sh", "-c", `echo hello-log; echo "$FOO $KEEPER_SERVICE $(pwd)" > "$KEEPER_SERVICE_DIR/seen"; exec sleep 3600`},
		Env: map[string]string{"FOO": "bar"}}
	if err := s.Finish(r.home); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { r.sup.Stop(name, 0) })
	return s
}

// spinFile waits (without a clock) until the file exists and returns its text.
func spinFile(t *testing.T, p string) string {
	t.Helper()
	for range 50_000_000 {
		if b, err := os.ReadFile(p); err == nil && strings.HasSuffix(string(b), "\n") {
			return string(b)
		}
		runtime.Gosched()
	}
	t.Fatalf("%s never appeared", p)
	return ""
}

func noReleases(t *testing.T, s *services.Service) {
	t.Helper()
	for _, n := range []string{"current", "releases"} {
		if _, err := os.Lstat(filepath.Join(s.Dir, n)); !os.IsNotExist(err) {
			t.Fatalf("external service has %s: %v", n, err)
		}
	}
}

// test:external-service-runs-and-restarts-like-host (D-357): keeper starts a
// boot=true external service from reconcile with the declared argv and env in
// the service directory (no current/ or releases/), logs to
// <dir>/logs/<name>.log, lists it in status, and stop, start and restart work.
func TestExternalServiceRunsAndRestartsLikeHost(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.external("ollama")
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	pid0, up := r.sup.Running(s.Name)
	if !up {
		t.Fatal("boot=true external service was not started")
	}
	wantDir, _ := filepath.EvalSymlinks(s.Dir)
	if got := strings.TrimSpace(spinFile(t, filepath.Join(s.Dir, "seen"))); got != "bar ollama "+wantDir {
		t.Fatalf("service saw %q, want env and cwd %q", got, "bar ollama "+wantDir)
	}
	if b, _ := os.ReadFile(filepath.Join(s.Dir, "logs", "ollama.log")); !strings.Contains(string(b), "hello-log") {
		t.Fatalf("log: %q", b)
	}
	noReleases(t, s)
	if st := StatusText(r.home, map[string]*services.Service{s.Name: s}); !strings.Contains(st, "ollama") || !strings.Contains(st, "运行中") || !strings.Contains(st, "外部") || strings.Contains(st, "未部署") {
		t.Fatalf("status: %q", st)
	}
	poll := func(req Request) {
		t.Helper()
		if err := Enqueue(r.home, req); err != nil {
			t.Fatal(err)
		}
		if err := k.Poll(ctx); err != nil {
			t.Fatal(err)
		}
	}
	poll(Request{Service: s.Name, Manual: true, Restart: true})
	pid1, up := r.sup.Running(s.Name)
	if !up || pid1 == pid0 {
		t.Fatalf("restart: up %v pid %d was %d", up, pid1, pid0)
	}
	poll(Request{Service: s.Name, Manual: true, Stop: true})
	if _, up := r.sup.Running(s.Name); up {
		t.Fatal("service still running after stop")
	}
	if st := StatusText(r.home, map[string]*services.Service{s.Name: s}); !strings.Contains(st, "已停止（owner）") {
		t.Fatalf("status after stop: %q", st)
	}
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	if _, up := r.sup.Running(s.Name); up {
		t.Fatal("reconcile revived an owner-stopped external service")
	}
	poll(Request{Service: s.Name, Manual: true, Start: true})
	if pid2, up := r.sup.Running(s.Name); !up || pid2 == pid1 {
		t.Fatalf("start: up %v pid %d was %d", up, pid2, pid1)
	}
	noReleases(t, s)
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "已重启") || !strings.Contains(n, "已停止（owner）") || !strings.Contains(n, "已启动") ||
		strings.Contains(n, "foreman deploy") {
		t.Fatalf("owner notices: %q", n)
	}
}

// test:external-service-starts-with-env-file (D-471): an external service
// declared with env_file, loaded from services.toml like keeper does, starts
// with the file's variables (values verbatim) in its process environment.
func TestExternalServiceStartsWithEnvFile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	testkit.WriteFile(t, filepath.Join(r.home, "config", "env", "ollama.env"), "FOO=a=b # c\nPAD=  x  \n")
	all, err := services.Parse(r.home, "[services.ollama]\nway = \"external\"\nboot = true\nenv_file = \"env/ollama.env\"\n"+
		"run = [\"sh\", \"-c\", \"echo \\\"$FOO|$PAD|\\\" > $KEEPER_SERVICE_DIR/seen; exec sleep 3600\"]\n")
	if err != nil {
		t.Fatal(err)
	}
	s := all["ollama"]
	r.t.Cleanup(func() { r.sup.Stop(s.Name, 0) })
	k, _ := newKeeper(r, s)
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(spinFile(t, filepath.Join(s.Dir, "seen"))); got != "a=b # c|  x  |" {
		t.Fatalf("service saw %q", got)
	}
}

// test:external-service-deploy-refused (D-357): a deploy of an external
// service, by the keeper request or the Deployer, is refused with the owner's
// message and builds, installs and links nothing.
func TestExternalServiceDeployRefused(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.external("ollama")
	s.Boot = false
	k, owner := newKeeper(r, s)
	ctx := context.Background()
	if err := Enqueue(r.home, Request{Service: s.Name, Manual: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	want := "external services are not deployed; upgrade the program with its own package manager"
	if n := strings.Join(owner.notices, "\n"); !strings.Contains(n, "ollama") || !strings.Contains(n, want) {
		t.Fatalf("owner notices: %q", n)
	}
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true))
	if res.Result == ResultOK || !strings.Contains(res.Detail, want) {
		t.Fatalf("result: %+v", res)
	}
	noReleases(t, s)
	if _, err := os.Stat(filepath.Join(r.home, "keeper", "build")); !os.IsNotExist(err) {
		t.Fatalf("a build workspace was created: %v", err)
	}
	if _, up := r.sup.Running(s.Name); up {
		t.Fatal("refused deploy started the service")
	}
}

// test:external-status-shows-program-version (D-475): after keeper starts an
// external service from reconcile, `foreman status` shows the program's
// short identity; when the program on disk is replaced the line says the
// update takes effect after a restart, and a manual restart clears it.
func TestExternalStatusShowsProgramVersion(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	bin := filepath.Join(t.TempDir(), "ollama")
	put := func(body string, day int) {
		t.Helper()
		when := time.Date(2026, time.December, day, 9, 0, 0, 0, time.Local)
		testkit.WriteFile(t, bin+".new", body)
		if err := os.Chmod(bin+".new", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(bin+".new", when, when); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(bin+".new", bin); err != nil {
			t.Fatal(err)
		}
	}
	put("#!/bin/sh\nexec sleep 3600\n", 10)
	s := r.external("ollama")
	s.Run = []string{bin}
	k, _ := newKeeper(r, s)
	m := map[string]*services.Service{s.Name: s}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := line(StatusText(r.home, m), s.Name); !strings.Contains(l, "程序 12-10 更新") || strings.Contains(l, "重启后生效") {
		t.Fatalf("after start: %q", l)
	}
	put("#!/bin/sh\nexec sleep 3601\n", 14)
	if l := line(StatusText(r.home, m), s.Name); !strings.Contains(l, "程序 12-10 更新") || !strings.Contains(l, "程序已更新，重启后生效") {
		t.Fatalf("after the program changed: %q", l)
	}
	if err := Enqueue(r.home, Request{Service: s.Name, Manual: true, Restart: true}); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	if l := line(StatusText(r.home, m), s.Name); !strings.Contains(l, "程序 12-14 更新") || strings.Contains(l, "重启后生效") {
		t.Fatalf("after the restart: %q", l)
	}
}
