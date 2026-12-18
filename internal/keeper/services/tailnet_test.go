package services

import (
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
