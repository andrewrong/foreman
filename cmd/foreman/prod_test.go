package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
)

func prodHome(t *testing.T) string {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "fmp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_CALLER", "")
	t.Setenv("FOREMAN_PROD_SOCK", "")
	t.Setenv("FOREMAN_PROD_UNAVAILABLE", "")
	if err := os.MkdirAll(filepath.Join(home, "db"), 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

// D-335: foreman prod forwards to foremand over the socket; the daemon's
// answer is printed, a refusal is a non-zero exit with its reason.
func TestProdCliRoundtripViaForemand(t *testing.T) {
	home := prodHome(t)
	ln, err := server.Listen(home)
	if err != nil {
		t.Fatal(err)
	}
	var got []server.ProdRequest
	src := server.Source{Prod: &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		got = append(got, r)
		if r.Tool == "log" && r.Target == "secret" {
			return "", errors.New("denied (unknown-service): not a declared service")
		}
		return "output of " + r.Tool, nil
	}}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = server.Serve(ctx, ln, src.Handler()) }()
	defer func() { cancel(); <-done }()

	t.Setenv("FOREMAN_CALLER", "ann")
	var out, errb bytes.Buffer
	for _, tt := range []struct {
		args []string
		want server.ProdRequest
	}{
		{[]string{"prod", "demo", "list"}, server.ProdRequest{Project: "demo", Tool: "list", As: "ann"}},
		{[]string{"prod", "--as", "bob", "demo", "log", "api", "--since", "2h", "--grep", "err", "--tail", "20"},
			server.ProdRequest{Project: "demo", Tool: "log", Target: "api", Since: "2h", Grep: "err", Tail: 20, As: "bob"}},
		{[]string{"prod", "demo", "sql", "app", "select 1"}, server.ProdRequest{Project: "demo", Tool: "sql", Target: "app", Stmt: "select 1", As: "ann"}},
		{[]string{"prod", "demo", "http", "web"}, server.ProdRequest{Project: "demo", Tool: "http", Target: "web", As: "ann"}},
		{[]string{"prod", "demo", "http", "web", "/macro?x=y"}, server.ProdRequest{Project: "demo", Tool: "http", Target: "web", Path: "/macro?x=y", As: "ann"}},
		{[]string{"prod", "demo", "audit", "--since", "1h"}, server.ProdRequest{Project: "demo", Tool: "audit", Since: "1h", As: "ann"}},
	} {
		out.Reset()
		errb.Reset()
		code := run(tt.args, &out, &errb)
		if code != 0 || out.String() != "output of "+tt.want.Tool+"\n" {
			t.Errorf("%v: code %d, stdout %q, stderr %q", tt.args, code, out.String(), errb.String())
		}
		if last := got[len(got)-1]; last != tt.want {
			t.Errorf("%v: daemon saw %+v, want %+v", tt.args, last, tt.want)
		}
	}

	out.Reset()
	errb.Reset()
	if code := run([]string{"prod", "demo", "log", "secret"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "unknown-service") || out.Len() != 0 {
		t.Errorf("refusal: code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	for _, args := range [][]string{{"prod"}, {"prod", "demo"}, {"prod", "demo", "nope"}, {"prod", "demo", "sql", "app"}, {"prod", "demo", "list", "extra"}, {"prod", "demo", "list", "--out", "f"}, {"prod", "demo", "http", "web", "--out"}} {
		if code := run(args, &out, &errb); code != 2 {
			t.Errorf("%v: code %d, want a usage error", args, code)
		}
	}
}

// D-335: there is no direct fallback; with foremand down the command fails
// and says so.
func TestProdCliFailsWhenForemandDown(t *testing.T) {
	prodHome(t)
	t.Setenv("FOREMAN_CALLER", "ann")
	var out, errb bytes.Buffer
	if code := run([]string{"prod", "demo", "list"}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "not running") || out.Len() != 0 {
		t.Errorf("code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
}

// test:prod-cli-uses-session-socket (D-337): a session finds its own socket in
// FOREMAN_PROD_SOCK; the call goes there, not to the daemon socket, needs no
// FOREMAN_HOME and carries no name of its own.
func TestProdCliUsesSessionSocket(t *testing.T) {
	prodHome(t)
	t.Setenv("FOREMAN_HOME", "")
	t.Setenv("FOREMAN_CALLER", "mallory")
	dir, err := os.MkdirTemp("/tmp", "fms")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	var got []server.ProdRequest
	socks := server.NewProdSockets(&server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		got = append(got, r)
		return "from the session socket", nil
	}})
	path, err := socks.Open("run-9", dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FOREMAN_PROD_SOCK", path)
	var out, errb bytes.Buffer
	if code := run([]string{"prod", "demo", "list"}, &out, &errb); code != 0 || out.String() != "from the session socket\n" {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out.String(), errb.String())
	}
	if len(got) != 1 || got[0].Run != "run-9" || got[0].As != "" {
		t.Errorf("daemon saw %+v, want the run and no name", got)
	}
	socks.Close("run-9")
	out.Reset()
	errb.Reset()
	if code := run([]string{"prod", "demo", "list"}, &out, &errb); code != 1 || out.Len() != 0 {
		t.Errorf("after the session ended: code %d, stdout %q", code, out.String())
	}
}

// test:prod-cli-reports-unavailable-session (D-339): a session told that foreman
// prod is unavailable says why and does not claim the daemon is down, even when
// a socket path is also set.
func TestProdCliReportsUnavailableSession(t *testing.T) {
	prodHome(t)
	t.Setenv("FOREMAN_PROD_SOCK", "/nonexistent/prod.sock")
	t.Setenv("FOREMAN_PROD_UNAVAILABLE", "project access.local_bind is off")
	var out, errb bytes.Buffer
	code := run([]string{"prod", "demo", "list"}, &out, &errb)
	want := "foreman prod is unavailable in this session: project access.local_bind is off\n"
	if code != 1 || errb.String() != want || out.Len() != 0 {
		t.Errorf("code %d, stdout %q, stderr %q, want stderr %q", code, out.String(), errb.String(), want)
	}
}

// test:prod-cli-reports-vanished-session-socket (D-339): FOREMAN_PROD_SOCK is
// set but nothing listens (the daemon restarted while the session ran): the
// error names the session socket, not "start foreman daemon first".
func TestProdCliReportsVanishedSessionSocket(t *testing.T) {
	prodHome(t)
	t.Setenv("FOREMAN_PROD_SOCK", "/nonexistent/prod.sock")
	var out, errb bytes.Buffer
	code := run([]string{"prod", "demo", "list"}, &out, &errb)
	msg := errb.String()
	if code != 1 || out.Len() != 0 || !strings.Contains(msg, "prod socket") || !strings.Contains(msg, "restarted") ||
		!strings.Contains(msg, "access.local_bind") || strings.Contains(msg, "start foreman daemon") {
		t.Errorf("code %d, stdout %q, stderr %q", code, out.String(), msg)
	}
}
