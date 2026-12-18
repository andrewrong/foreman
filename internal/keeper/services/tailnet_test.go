package services

import (
	"os"
	"strings"
	"testing"
)

// test:tailnet-config-defaults (D-511): no [services.<svc>.tailnet] table means
// no exposure; a table that turns it on defaults to https, the tool name
// tailnet-serve and the port of the health URL, and each of them can be set.
func TestTailnetConfigDefaults(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", `
[services.plain]
way = "docker"
repo = "acme/plain"

[services.web]
way = "docker"
repo = "acme/web"
health = "http://127.0.0.1:28080/healthz"
[services.web.tailnet]
on = true

[services.api]
way = "docker"
repo = "acme/api"
[services.api.tailnet]
on = true
port = 9000
proto = "http"
tool = "/opt/bin/tailnet-serve"

[services.off]
way = "docker"
repo = "acme/off"
[services.off.tailnet]
on = false
`)
	if err != nil {
		t.Fatal(err)
	}
	if all["plain"].Tailnet.On || all["off"].Tailnet.On {
		t.Errorf("exposure is off unless the table says on: %+v %+v", all["plain"].Tailnet, all["off"].Tailnet)
	}
	if got, want := all["web"].Tailnet, (Tailnet{On: true, Proto: "https", Port: 28080, Tool: "tailnet-serve"}); got != want {
		t.Errorf("web tailnet = %+v, want %+v", got, want)
	}
	if got, want := all["api"].Tailnet, (Tailnet{On: true, Proto: "http", Port: 9000, Tool: "/opt/bin/tailnet-serve"}); got != want {
		t.Errorf("api tailnet = %+v, want %+v", got, want)
	}
}

// test:tailnet-config-rejects-bad-values (D-511): a proto that is not https or
// http, a port out of range, an exposure with no port to forward, and an
// unknown key are validation errors that name the key.
func TestTailnetConfigRejectsBadValues(t *testing.T) {
	t.Parallel()
	const web = "[services.web]\nway = \"docker\"\nrepo = \"acme/web\"\n[services.web.tailnet]\n"
	for _, c := range []struct{ name, toml, want string }{
		{"bad proto", web + "on = true\nport = 80\nproto = \"ftp\"", `tailnet.proto "ftp" is not https or http`},
		{"port too big", web + "on = true\nport = 70000", "tailnet.port 70000 is not a port"},
		{"negative port", web + "on = true\nport = -1", "tailnet.port -1 is not a port"},
		{"nothing to forward", web + "on = true", "tailnet.port is not set and the service has no health URL to take it from"},
		{"unknown key", web + "loud = true", "unknown key services.web.tailnet.loud"},
	} {
		_, err := Parse("/h", c.toml)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err %v, want it to contain %q", c.name, err, c.want)
		}
	}
}

func builtinWeb(t *testing.T) *Service {
	t.Helper()
	s := &Service{Name: "base", Way: "host", Repo: "acme/base", Build: []string{"true"}, Artifacts: []string{"bin/x"},
		Run: []string{"./bin/x"}, Health: "http://127.0.0.1:27741/healthz", Deploy: "auto",
		Tailnet: Tailnet{On: true}}
	if err := s.Finish(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	return s
}

// test:tailnet-partial-override-merges-onto-builtin (D-511): a services.toml
// entry that holds only a tailnet table changes just that table of the
// built-in service; the rest of the declaration stays.
func TestTailnetPartialOverrideMergesOntoBuiltin(t *testing.T) {
	t.Parallel()
	b := builtinWeb(t)
	got, err := ParseOver(t.TempDir(), "[services.base.tailnet]\nproto = \"http\"\n", os.ReadFile, map[string]*Service{"base": b})
	if err != nil {
		t.Fatal(err)
	}
	s := got["base"]
	if s == nil || s.Repo != "acme/base" || strings.Join(s.Run, " ") != "./bin/x" || s.Health != b.Health {
		t.Fatalf("service = %+v", s)
	}
	if !s.Tailnet.On || s.Tailnet.Proto != "http" || s.Tailnet.Port != 27741 {
		t.Fatalf("tailnet = %+v, want on, http, 27741 (only proto overridden)", s.Tailnet)
	}
	off, err := ParseOver(t.TempDir(), "[services.base.tailnet]\non = false\n", os.ReadFile, map[string]*Service{"base": b})
	if err != nil || off["base"].Tailnet.On || off["base"].Tailnet.Proto != "https" || off["base"].Tailnet.Port != 27741 {
		t.Fatalf("off: %+v err %v", off["base"], err)
	}
	if !b.Tailnet.On {
		t.Error("the built-in value was modified in place")
	}
	if rest, err := ParseOver(t.TempDir(), "", os.ReadFile, map[string]*Service{"base": b}); err != nil || rest["base"] == nil || !rest["base"].Tailnet.On {
		t.Fatalf("no override: %+v err %v", rest, err)
	}
}

// test:tailnet-partial-override-needs-a-builtin (D-511): a tailnet-only entry
// for a service that is not built in is an error in keeper's parse, and is
// ignored by the plain parse other readers use.
func TestTailnetPartialOverrideNeedsABuiltin(t *testing.T) {
	t.Parallel()
	text := "[services.nope.tailnet]\non = true\nport = 1234\n"
	if _, err := ParseOver(t.TempDir(), text, os.ReadFile, nil); err == nil || !strings.Contains(err.Error(), "nope") {
		t.Fatalf("err = %v", err)
	}
	got, err := Parse(t.TempDir(), text)
	if err != nil || len(got) != 0 {
		t.Fatalf("plain parse: %v err %v", got, err)
	}
}

// test:tailnet-top-level-tool (D-511): [tailnet] tool names the tool of every
// service, built-in ones included; a service's own tool wins.
func TestTailnetTopLevelTool(t *testing.T) {
	t.Parallel()
	text := "[tailnet]\ntool = \"/opt/ts/tailnet-serve\"\n" +
		"[services.a]\nway = \"host\"\nrepo = \"acme/a\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/a\"]\nhealth = \"http://127.0.0.1:3000/h\"\n[services.a.tailnet]\non = true\n" +
		"[services.b]\nway = \"host\"\nrepo = \"acme/b\"\nbuild = [\"true\"]\nartifacts = [\"bin\"]\nrun = [\"./bin/b\"]\nhealth = \"http://127.0.0.1:3001/h\"\n[services.b.tailnet]\non = true\ntool = \"/own/ts\"\n"
	got, err := ParseOver(t.TempDir(), text, os.ReadFile, map[string]*Service{"base": builtinWeb(t)})
	if err != nil {
		t.Fatal(err)
	}
	if got["a"].Tailnet.Tool != "/opt/ts/tailnet-serve" || got["b"].Tailnet.Tool != "/own/ts" || got["base"].Tailnet.Tool != "/opt/ts/tailnet-serve" {
		t.Fatalf("tools a=%q b=%q base=%q", got["a"].Tailnet.Tool, got["b"].Tailnet.Tool, got["base"].Tailnet.Tool)
	}
	plain, err := Parse(t.TempDir(), text)
	if err != nil || plain["a"].Tailnet.Tool != "/opt/ts/tailnet-serve" {
		t.Fatalf("plain parse: %v", err)
	}
}
