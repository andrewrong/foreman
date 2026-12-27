package opscmd_test

import (
	"bytes"
	"context"
	"errors"
	"github.com/andrewrong/foreman/internal/cli/clitest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/api/server"
	"github.com/andrewrong/foreman/internal/testkit"
)

func prodHome(t *testing.T) string {
	t.Helper()
	home := clitest.ShortHome(t)
	t.Setenv("FOREMAN_HOME", home)
	t.Setenv("FOREMAN_CALLER", "")
	t.Setenv("FOREMAN_PIPELINE_SESSION", "") // these tests may run inside a session
	testkit.Mkdir(t, filepath.Join(home, "db"))
	return home
}

// D-335: foreman prod forwards to foremand over the socket; the daemon's
// answer is printed, a refusal is a non-zero exit with its reason.
func TestProdCliRoundtripViaForemand(t *testing.T) {
	home := prodHome(t)
	var got []server.ProdRequest
	src := server.Source{Prod: &server.ProdHooks{Do: func(_ context.Context, r server.ProdRequest) (string, error) {
		got = append(got, r)
		if r.Tool == "log" && r.Target == "secret" {
			return "", errors.New("denied (unknown-service): not a declared service")
		}
		return "output of " + r.Tool, nil
	}}}
	clitest.ServeSource(t, home, src)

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

// test:prod-refused-in-pipeline-session (D-648): foreman prod run inside a
// pipeline session says it has no live data and never reaches the daemon.
func TestProdRefusedInPipelineSession(t *testing.T) {
	home := prodHome(t)
	called := false
	clitest.ServeSource(t, home, server.Source{Prod: &server.ProdHooks{Do: func(context.Context, server.ProdRequest) (string, error) {
		called = true
		return "live data", nil
	}}})
	t.Setenv("FOREMAN_PIPELINE_SESSION", "1")
	var out, errb bytes.Buffer
	code := run([]string{"prod", "demo", "list"}, &out, &errb)
	want := "foreman prod: this is a foreman pipeline session; it has no access to live data. Use the samples in the requirement and report what you could not verify.\n"
	if code != 1 || out.Len() != 0 || errb.String() != want || called {
		t.Errorf("code %d, daemon called %v, stdout %q, stderr %q", code, called, out.String(), errb.String())
	}
}
