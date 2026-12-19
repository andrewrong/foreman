package toolwire

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

// toolsDaemon serves the real /v1/tools route over a unix socket with hook.
func toolsDaemon(t *testing.T, hook func(ctx context.Context, op, tool, version string) (string, error)) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tl")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: server.Source{Tools: hook}.Handler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

// test:tools-command (D-537): `foreman tools [list]` prints the daemon's table
// text; `foreman tools set <tool> <version>` sends the set and prints the
// answer; a refusal is an error line and exit 1; a malformed command is usage
// and exit 2 without calling the daemon.
func TestToolsCommand(t *testing.T) {
	var calls [][3]string
	sock := toolsDaemon(t, func(_ context.Context, op, tool, version string) (string, error) {
		calls = append(calls, [3]string{op, tool, version})
		if tool == "ruby" {
			return "", errors.New("未知工具 \"ruby\"")
		}
		return "reply for " + op + " " + tool, nil
	})
	run := func(args ...string) (int, string, string) {
		var out, errb bytes.Buffer
		code := RunCLI(args, sock, &out, &errb)
		return code, out.String(), errb.String()
	}
	for _, args := range [][]string{{}, {"list"}} {
		if code, out, _ := run(args...); code != 0 || !strings.Contains(out, "reply for list") {
			t.Errorf("%v: %d %q", args, code, out)
		}
	}
	if code, out, _ := run("set", "go", "1.27.9"); code != 0 || !strings.Contains(out, "reply for set go") {
		t.Errorf("set: %d %q", code, out)
	}
	if got := calls[len(calls)-1]; got != [3]string{"set", "go", "1.27.9"} {
		t.Errorf("daemon got %v", got)
	}
	n := len(calls)
	if code, _, e := run("set", "ruby", "3.4.0"); code != 1 || !strings.Contains(e, "ruby") {
		t.Errorf("refusal: %d %q", code, e)
	}
	for _, bad := range [][]string{{"set"}, {"set", "go"}, {"set", "go", "1", "2"}, {"frob"}, {"list", "x"}, {"set", "", "1"}} {
		if code, _, e := run(bad...); code != 2 || !strings.Contains(e, "usage") {
			t.Errorf("%v: %d %q", bad, code, e)
		}
	}
	if len(calls) != n+1 {
		t.Errorf("malformed commands reached the daemon: %v", calls[n:])
	}
}
