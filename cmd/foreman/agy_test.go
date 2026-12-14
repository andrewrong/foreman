package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// foreman agy sends window, model and prompt to the daemon (D-426).
// test:window-agy-cli (D-426)
func TestWindowAgyCLI(t *testing.T) {
	home, _ := os.MkdirTemp("/tmp", "fmg")
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_ROLE", "req-a")
	os.MkdirAll(home+"/db", 0o700)
	ln, _ := server.Listen(home)
	src := server.Source{WindowCap: func(_ context.Context, w, c, arg, in string) (string, error) {
		return w + "|" + c + "|" + arg + "|" + in, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { _ = server.Serve(ctx, ln, src.Handler()) }()
	t.Cleanup(cancel)
	var out, errb bytes.Buffer
	if code := run([]string{"agy", "-m", "m1", "q"}, &out, &errb); code != 0 || !strings.Contains(out.String(), "req-a|agy|m1|q") {
		t.Errorf("%d %q %q", code, out.String(), errb.String())
	}
}
