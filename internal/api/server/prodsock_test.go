package server_test

import (
	"context"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/api/client"
	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/testkit"
)

// shortDir is a short temp dir: unix socket paths are limited on macOS.
func shortDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp(testkit.ShortRoot(), "pss")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

type seen struct {
	mu   sync.Mutex
	reqs []server.ProdRequest
}

func (s *seen) hooks() *server.ProdHooks {
	return &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.reqs = append(s.reqs, r)
		return "ok", nil
	}}
}

func unixClient(path string) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", path)
	}}}
}

// test:prod-session-socket-serves-only-prod (D-337): the socket in the run
// directory answers POST /v1/prod and nothing else.
func TestProdSessionSocketServesOnlyProd(t *testing.T) {
	var sn seen
	socks := server.NewProdSockets(sn.hooks())
	path, err := socks.Open("r1", shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer socks.Close("r1")
	hc := unixClient(path)
	for _, p := range []string{"/v1/status", "/v1/requests", "/v1/prod/x", "/"} {
		resp, err := hc.Get("http://unix" + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound && resp.StatusCode != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: status %d, want 404 or 405", p, resp.StatusCode)
		}
	}
	resp, err := hc.Post("http://unix/v1/submit", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("POST /v1/submit: status %d, want 404", resp.StatusCode)
	}
	msg, err := client.Prod(context.Background(), path, server.ProdRequest{Project: "p", Tool: "list"})
	if err != nil || msg != "ok" {
		t.Errorf("prod over the session socket: %q, %v", msg, err)
	}
}

// test:prod-session-socket-identifies-the-run (D-337): the caller is the run
// that owns the socket; a name the client sends is dropped, and
// the shared daemon socket never accepts a run id from a client.
func TestProdSessionSocketIdentifiesTheRun(t *testing.T) {
	var sn seen
	socks := server.NewProdSockets(sn.hooks())
	path, err := socks.Open("r7", shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	defer socks.Close("r7")
	_, err = client.Prod(context.Background(), path, server.ProdRequest{Project: "p", Tool: "sql", As: "mallory"})
	if err != nil {
		t.Fatal(err)
	}
	if got := sn.reqs[0]; got.Run != "r7" || got.As != "" {
		t.Errorf("hooks saw %+v, want Run r7 with As cleared", got)
	}

	home := shortDir(t)
	if err := os.MkdirAll(home+"/db", 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, server.Source{Prod: sn.hooks()}.Handler()) }()
	defer func() { cancel(); <-done }()
	resp, err := unixClient(server.SocketPath(home)).Post("http://unix"+server.ProdPath, "application/json",
		strings.NewReader(`{"project":"p","tool":"list","as":"ann","Run":"r7","run":"r7"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := sn.reqs[len(sn.reqs)-1]; got.Run != "" || got.As != "ann" {
		t.Errorf("daemon socket passed %+v, want Run empty", got)
	}
}

// test:prod-session-socket-closes-with-the-session (D-337): Close removes the
// socket file and nothing answers any more; closing twice is harmless.
func TestProdSessionSocketClosesWithTheSession(t *testing.T) {
	var sn seen
	socks := server.NewProdSockets(sn.hooks())
	path, err := socks.Open("r1", shortDir(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("socket not there while the session runs: %v", err)
	}
	socks.Close("r1")
	socks.Close("r1")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("socket file still there after Close: %v", err)
	}
	if _, err := client.Prod(context.Background(), path, server.ProdRequest{Project: "p", Tool: "list"}); err == nil {
		t.Error("a call over a closed session socket succeeded")
	}
}
