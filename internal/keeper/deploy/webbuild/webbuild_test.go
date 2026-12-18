package webbuild_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/deploy/deploytest"
	"github.com/andrewrong/foreman/internal/keeper/deploy/webbuild"
	"github.com/andrewrong/foreman/internal/testkit"
)

// webRig is a deploy rig whose repository is the one with a web/ project and
// whose PATH has a fake pnpm that logs its argv and writes web/dist.
type webRig struct {
	*deploytest.Rig
	log  string // one line per pnpm call
	fail string // pnpm build fails while this file exists
	n    int
}

func newWebRig(t *testing.T, repo string) *webRig {
	t.Helper()
	r := deploytest.New(t)
	bin := t.TempDir()
	w := &webRig{Rig: r, log: filepath.Join(bin, "pnpm.log"), fail: filepath.Join(bin, "fail")}
	script := "#!/bin/sh\necho \"$(pwd | sed 's|.*/||') $*\" >> '" + w.log + "'\n" +
		"if [ \"$1\" = build ]; then\n  [ -e '" + w.fail + "' ] && exit 1\n  mkdir -p dist && echo built > dist/index.html\nfi\n"
	testkit.WriteFileMode(t, filepath.Join(bin, "pnpm"), script, 0o755)
	r.Dep.Environ = func() []string { return append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH")) }
	b := &webbuild.Builder{Repo: repo, Clock: r.Clk}
	r.Dep.PreBuild = b.PreBuild
	return w
}

func (w *webRig) pnpmLog() string { return deploytest.Read(w.log) }

func (w *webRig) pnpmRuns() int { return strings.Count(w.pnpmLog(), " build") }

func (w *webRig) writeWeb(rel, body string) {
	w.T.Helper()
	p := filepath.Join(w.Remote, "web", rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		w.T.Fatal(err)
	}
	testkit.WriteFileMode(w.T, p, body, 0o644)
}

func (w *webRig) deployNow() deploy.Result {
	w.T.Helper()
	w.n++
	w.Put("n", strings.Repeat("x", w.n))
	w.Commit("ok")
	return w.Deploy(w.Service("svc", nil))
}

// TestDeployBuildsWebWhenSourceChanged: the keeper builds web/ with pnpm
// before the go build exactly when the hash of the web sources differs from the
// one recorded with the last good web build (D-490).
func TestDeployBuildsWebWhenSourceChanged(t *testing.T) {
	t.Parallel()
	w := newWebRig(t, "acme/app")
	w.writeWeb("package.json", "{}\n")
	w.writeWeb("src/app.ts", "one\n")

	if res := w.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("first: %+v", res)
	}
	if got := w.pnpmLog(); got != "web install --frozen-lockfile\nweb build\n" {
		t.Fatalf("pnpm calls = %q", got)
	}
	if _, err := os.Stat(filepath.Join(w.Home, "keeper", "build", "acme", "app", "web", "dist", webbuild.HashFile)); err != nil {
		t.Fatalf("hash not recorded: %v", err)
	}

	// Nothing under web/ changed: no pnpm.
	if res := w.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("second: %+v", res)
	}
	if n := w.pnpmRuns(); n != 1 {
		t.Fatalf("pnpm build ran %d times, want 1", n)
	}

	// A web source changed: built again.
	w.writeWeb("src/app.ts", "two\n")
	if res := w.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("third: %+v", res)
	}
	if n := w.pnpmRuns(); n != 2 {
		t.Fatalf("pnpm build ran %d times, want 2", n)
	}

	// A failed web build is not fatal: the deploy goes on, the owner is told,
	// and the hash is not recorded so the next deploy tries again.
	if err := os.WriteFile(w.fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	w.writeWeb("src/app.ts", "three\n")
	if res := w.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("failing web build stopped the deploy: %+v", res)
	}
	if !strings.Contains(w.Notices(), "web") {
		t.Fatalf("owner not told: %q", w.Notices())
	}
	os.Remove(w.fail)
	if res := w.deployNow(); res.Result != deploy.ResultOK || w.pnpmRuns() != 4 {
		t.Fatalf("retry after failure: %+v runs %d", res, w.pnpmRuns())
	}
}

// TestDeploySkipsWebBuildWithoutProject: a repository without web/package.json,
// and a repository that is not the web one, never run pnpm.
func TestDeploySkipsWebBuildWithoutProject(t *testing.T) {
	t.Parallel()
	w := newWebRig(t, "acme/app")
	if res := w.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("no web project: %+v", res)
	}
	o := newWebRig(t, "acme/other")
	o.writeWeb("package.json", "{}\n")
	if res := o.deployNow(); res.Result != deploy.ResultOK {
		t.Fatalf("other repo: %+v", res)
	}
	if b := w.pnpmLog() + o.pnpmLog(); b != "" {
		t.Fatalf("pnpm ran: %q", b)
	}
}

// TestWebServiceDeclaration: the built-in service runs `foreman web` from the
// shared foreman build and is healthy on /healthz of web.listen.
func TestWebServiceDeclaration(t *testing.T) {
	t.Parallel()
	s := webbuild.Service(t.TempDir(), "acme/foreman", "127.0.0.1:27741")
	if s.Name != webbuild.Name || strings.Join(s.Run, " ") != "./bin/foreman web" || s.Health != "http://127.0.0.1:27741/healthz" || !s.ShareBuild {
		t.Fatalf("service = %+v", s)
	}
}

// test:web-service-tailnet-on (D-511): the built-in web service exposes itself
// on the tailnet by default, over https, on the port of web.listen.
func TestWebServiceTailnetOn(t *testing.T) {
	t.Parallel()
	s := webbuild.Service(t.TempDir(), "acme/foreman", "127.0.0.1:27741")
	if !s.Tailnet.On || s.Tailnet.Proto != "https" || s.Tailnet.Port != 27741 {
		t.Fatalf("tailnet = %+v", s.Tailnet)
	}
}
