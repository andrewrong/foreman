package client

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// test:client-post (D-506): Post sends the JSON body to the daemon socket and
// returns the status and body as they are (a refusal is not an error); a socket
// nobody listens on is ErrUnreachable.
func TestClientPost(t *testing.T) {
	dir, err := os.MkdirTemp("", "cp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	var gotBody, gotType string
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBody, gotType = string(b), r.Header.Get("Content-Type")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"allowed":false}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	status, body, err := Post(context.Background(), sock, "/v1/ops/sync-now", []byte(`{"source":"web"}`))
	if err != nil || status != http.StatusTooManyRequests || string(body) != `{"allowed":false}` || gotBody != `{"source":"web"}` || gotType != "application/json" {
		t.Fatalf("status %d body %s sent %q (%s): %v", status, body, gotBody, gotType, err)
	}
	if _, _, err := Post(context.Background(), filepath.Join(dir, "none.sock"), "/x", nil); !errors.Is(err, ErrUnreachable) {
		t.Fatalf("err = %v, want ErrUnreachable", err)
	}
}
