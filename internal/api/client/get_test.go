package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// D-490: Get is the web passthrough: the daemon's status and body come back
// untouched; a socket nobody listens on is ErrUnreachable, not an HTTP status.
func TestClientGetPassthrough(t *testing.T) {
	dir, err := os.MkdirTemp("", "fm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ctx := context.Background()
	if _, _, err := Get(ctx, sock, "/v1/status"); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("no listener: err = %v, want ErrUnreachable", err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/status", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("method %s", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"daemon":"up"}`))
	})
	mux.HandleFunc("/v1/teapot", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusTeapot) })
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	status, body, err := Get(ctx, sock, "/v1/status")
	if err != nil || status != 200 || string(body) != `{"daemon":"up"}` {
		t.Fatalf("status %d body %q err %v", status, body, err)
	}
	status, _, err = Get(ctx, sock, "/v1/teapot")
	if err != nil || status != http.StatusTeapot {
		t.Fatalf("status %d err %v: an HTTP error is a status, not a transport error", status, err)
	}
}
