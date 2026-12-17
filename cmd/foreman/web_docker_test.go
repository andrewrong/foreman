package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/dockerway"
)

// test:web-serves-docker-way-service (D-493): a docker-way service shipped by
// the real keeper (fake docker CLI) shows its real health through `foreman
// web` over HTTP, with way and project from services.toml, and a container
// that stops shows up as an open failure episode in /api/services/history.
func TestWebServesDockerWayService(t *testing.T) {
	dk := newDockerKeeper(t, dockerService)
	dk.deployed(t)
	dk.clk.Advance(dockerway.DefaultWatchEvery) // the watch fills in the container state
	dk.poll(t)

	// The keeper is running: hold its lock the way `foreman keeper` does.
	if err := os.MkdirAll(filepath.Join(dk.home, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	lf, err := os.OpenFile(filepath.Join(dk.home, "run", "keeper.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { lf.Close() })
	if err := syscall.Flock(int(lf.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	addr := freePort(t)
	writeConfig(t, dk.home, map[string]string{"runtime.toml": keeperRuntimeTOML + fmt.Sprintf("\n[web]\nlisten = %q\n", addr)})
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() { done <- serveWebAt(ctx, dk.home, dk.clk, &errb, ready) }()
	select {
	case <-ready:
	case rc := <-done:
		t.Fatalf("exited %d: %s", rc, errb.String())
	case <-time.After(10 * time.Second): // hang-guard
		t.Fatal("not listening")
	}
	t.Cleanup(func() { cancel(); <-done })

	get := func(path string, into any) {
		t.Helper()
		resp, err := http.Get("http://" + addr + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var env struct{ Data json.RawMessage }
		if err := json.NewDecoder(resp.Body).Decode(&env); err != nil || resp.StatusCode != 200 {
			t.Fatalf("%s: %d %v", path, resp.StatusCode, err)
		}
		if err := json.Unmarshal(env.Data, into); err != nil {
			t.Fatal(err)
		}
	}
	type svc struct{ Name, Way, Project, Status, Version string }
	services := func() svc {
		t.Helper()
		var sv struct{ Services []svc }
		get("/api/services", &sv)
		for _, s := range sv.Services {
			if s.Name == "web" {
				return s
			}
		}
		t.Fatalf("no web in %+v", sv.Services)
		return svc{}
	}
	got := services()
	if got.Name != "web" || got.Way != "docker" || got.Project != "acme/foreman" || got.Status != "ok" || !strings.HasPrefix(got.Version, dk.sha[:7]) {
		t.Fatalf("running docker service = %+v", got)
	}

	// The container goes away: the next watch records it and the web shows it.
	if err := os.Remove(os.Getenv("FAKE_DOCKER_STATE")); err != nil {
		t.Fatal(err)
	}
	dk.clk.Advance(dockerway.DefaultWatchEvery)
	dk.poll(t)
	if got := services(); got.Status == "ok" || got.Status == "unknown" {
		t.Fatalf("stopped docker service = %+v", got)
	}
	var hist struct {
		Services []struct {
			Name     string
			Episodes []struct{ Source, Started, Ended string }
		}
	}
	get("/api/services/history", &hist)
	for _, h := range hist.Services {
		if h.Name == "web" && len(h.Episodes) == 1 && h.Episodes[0].Source == "docker" && h.Episodes[0].Ended == "" {
			return
		}
	}
	t.Fatalf("history = %+v, want one open docker episode of web", hist)
}

// test:version-falls-back-to-vcs-revision (D-493): a binary built without
// -ldflags version stamping reports the git revision it was built from; a
// stamped version wins; no build info keeps "dev".
func TestVersionFallsBackToVcsRevision(t *testing.T) {
	info := func(settings ...debug.BuildSetting) func() (*debug.BuildInfo, bool) {
		return func() (*debug.BuildInfo, bool) { return &debug.BuildInfo{Settings: settings}, true }
	}
	rev := debug.BuildSetting{Key: "vcs.revision", Value: "0123456789abcdef0123"}
	for _, tc := range []struct {
		name, stamped string
		info          func() (*debug.BuildInfo, bool)
		want          string
	}{
		{"stamped", "v1.2.3", info(rev), "v1.2.3"},
		{"revision", "dev", info(rev), "0123456789ab"},
		{"dirty", "dev", info(rev, debug.BuildSetting{Key: "vcs.modified", Value: "true"}), "0123456789ab-dirty"},
		{"no vcs", "dev", info(), "dev"},
		{"no build info", "dev", func() (*debug.BuildInfo, bool) { return nil, false }, "dev"},
	} {
		if got := resolveVersion(tc.stamped, tc.info); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}
