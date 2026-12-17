package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/api/server"
)

const webHost = "mac.example.ts.net"

// webHome is a keeper home whose runtime.toml has a [web] section.
func webHome(t *testing.T, web string) string {
	t.Helper()
	home := keeperHome(t, appService)
	writeConfig(t, home, map[string]string{"runtime.toml": keeperRuntimeTOML + web})
	return home
}

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

// TestWebStartsWithZeroConfig: a home whose only web key is listen (no logins,
// no host) starts foreman web; a non-loopback web.listen is refused (D-490).
// The default port itself is asserted in TestWebConfig: binding a fixed port
// here would collide with a web already running on the machine.
func TestWebStartsWithZeroConfig(t *testing.T) {
	t.Parallel()
	addr := freePort(t)
	home := webHome(t, fmt.Sprintf("\n[web]\nlisten = %q\n", addr))
	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() { done <- serveWeb(ctx, home, &errb, ready) }()
	select {
	case a := <-ready:
		if a != addr {
			t.Errorf("listening on %s, want %s", a, addr)
		}
	case rc := <-done:
		t.Fatalf("exited %d without any web config: %s", rc, errb.String())
	case <-time.After(10 * time.Second): // hang-guard
		t.Fatal("not listening")
	}
	cancel()
	<-done

	bad := webHome(t, "\n[web]\nlisten = \"0.0.0.0:27741\"\n")
	if rc := serveWeb(context.Background(), bad, &errb, make(chan string, 1)); rc == 0 {
		t.Fatal("started on a non-loopback listen")
	}
}

// TestWebServesFromHome drives `foreman web` from its entry function with the
// real config, a fake foremand on the home's socket and the home's keeper
// files, and reads the answers over HTTP.
func TestWebServesFromHome(t *testing.T) {
	t.Parallel()
	addr := freePort(t)
	home := webHome(t, fmt.Sprintf("\n[web]\nlisten = %q\n", addr))
	sock := server.SocketPath(home)
	if err := os.MkdirAll(filepath.Dir(sock), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"requirements":[]}`)) })
	fake := &http.Server{Handler: mux}
	go func() { _ = fake.Serve(ln) }()
	t.Cleanup(func() { _ = fake.Close() })

	ctx, cancel := context.WithCancel(context.Background())
	ready := make(chan string, 1)
	done := make(chan int, 1)
	var errb bytes.Buffer
	go func() { done <- serveWeb(ctx, home, &errb, ready) }()
	select {
	case got := <-ready:
		if got != addr {
			t.Fatalf("listening on %s, want %s", got, addr)
		}
	case rc := <-done:
		t.Fatalf("exited %d: %s", rc, errb.String())
	case <-time.After(10 * time.Second): // hang-guard
		t.Fatal("not listening")
	}

	get := func(path string) (int, []byte) {
		req, _ := http.NewRequest("GET", "http://"+addr+path, nil)
		req.Host = webHost
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		return resp.StatusCode, b.Bytes()
	}

	code, body := get("/api/v1/status")
	var env struct {
		Build  string
		Daemon struct{ Up bool }
		Data   json.RawMessage
	}
	if err := json.Unmarshal(body, &env); err != nil || code != 200 || !env.Daemon.Up || string(env.Data) != `{"requirements":[]}` || env.Build != version {
		t.Fatalf("status: %d %s", code, body)
	}

	code, body = get("/api/services")
	var sv struct {
		Data struct {
			Keeper   string
			Services []struct{ Name, Status string }
		}
	}
	if err := json.Unmarshal(body, &sv); err != nil || code != 200 {
		t.Fatalf("services: %d %s", code, body)
	}
	names := map[string]string{}
	for _, s := range sv.Data.Services {
		names[s.Name] = s.Status
	}
	// The keeper's declared services are listed; nothing proves they run, so
	// none is ok.
	if _, ok := names["web"]; !ok || names["web"] == "ok" || sv.Data.Keeper != "not_running" {
		t.Fatalf("services = %v keeper %q", names, sv.Data.Keeper)
	}

	if c, _ := get("/healthz"); c != 200 {
		t.Fatalf("healthz %d", c)
	}

	cancel()
	select {
	case rc := <-done:
		if rc != 0 {
			t.Fatalf("exit %d: %s", rc, errb.String())
		}
	case <-time.After(10 * time.Second): // hang-guard
		t.Fatal("did not stop")
	}
}
