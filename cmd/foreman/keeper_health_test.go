package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/cli/clitest"
	"github.com/andrewrong/foreman/internal/cli/keepercmd"
	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/web"
)

// test:keeper-health-current-during-resume (D-728): a starting keeper that is
// still resuming its services is not reported stalled on the due of the keeper
// before it.
func TestKeeperHealthCurrentDuringResume(t *testing.T) {
	t.Parallel()
	var during func()
	lifecycle := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/resume" && during != nil {
			during()
		}
	}))
	t.Cleanup(lifecycle.Close)
	home := clitest.KeeperHome(t, `
[services.web]
way = "host"
repo = "acme/foreman"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
boot = true
lifecycle = "`+lifecycle.URL+`"
`)
	dir := filepath.Join(home, "services", "web")
	bin := filepath.Join(dir, "releases", "abc", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "web"), []byte("#!/bin/sh\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("releases", "abc"), filepath.Join(dir, "current")); err != nil {
		t.Fatal(err)
	}
	clk := clock.NewFake(time.Date(2027, 1, 1, 3, 0, 0, 0, time.UTC))
	all, eff, err := keepercmd.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	k, err := keepercmd.NewKeeper(home, clk, io.Discard, all, eff)
	if err != nil {
		t.Fatal(err)
	}
	k.DockerWatch = func(context.Context, []*services.Service) {}
	if err := k.Poll(context.Background()); err != nil { // starts web
		t.Fatal(err)
	}
	pid, up := k.Sup.Running("web")
	if !up {
		t.Fatal("web not started")
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL); _ = syscall.Kill(pid, syscall.SIGKILL) })

	// The next keeper starts long after the last one's round.
	if k, err = keepercmd.NewKeeper(home, clk, io.Discard, all, eff); err != nil {
		t.Fatal(err)
	}
	k.DockerWatch = func(context.Context, []*services.Service) {}
	clk.Advance(3 * supervise.StallAfter)
	clitest.HoldKeeperLock(t, home)
	h := web.New(web.Options{Home: home, Clock: clk})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var code int
	var body string
	during = func() {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz/keeper", nil))
		code, body = rec.Code, rec.Body.String()
		cancel()
	}
	if err := k.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if code != http.StatusOK {
		t.Fatalf("while resuming: %d %q", code, body)
	}
}
