package services

import (
	"strings"
	"testing"
)

const dockerGood = `
[services.web]
way = "docker"
repo = "acme/web"
health = "http://127.0.0.1:8081/health"
deploy = "auto"
`

// test:docker-service-declaration (D-345): way=docker takes compose and image
// with defaults, and refuses every key that only makes sense for a process
// keeper supervises; compose and image are refused on host.
func TestDockerServiceDeclaration(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", dockerGood)
	if err != nil {
		t.Fatal(err)
	}
	s := all["web"]
	if s.Compose != "compose.yaml" || s.Image != "web" || s.Dir != "/h/services/web" || s.Keep != 5 {
		t.Fatalf("defaults: %+v", s)
	}
	custom := strings.Replace(dockerGood, `deploy = "auto"`, "compose = \"deploy/compose.prod.yaml\"\nimage = \"acme-web\"", 1)
	all, err = Parse("/h", custom)
	if err != nil || all["web"].Compose != "deploy/compose.prod.yaml" || all["web"].Image != "acme-web" {
		t.Fatalf("custom: %v %+v", err, all["web"])
	}
	noHealth := strings.Replace(dockerGood, `health = "http://127.0.0.1:8081/health"`, "", 1)
	if _, err := Parse("/h", noHealth); err != nil {
		t.Fatalf("health is optional for docker: %v", err)
	}
	for name, tc := range map[string]struct{ line, want string }{
		"boot":        {"boot = true", "boot"},
		"build":       {`build = ["make"]`, "build"},
		"run":         {`run = ["./x"]`, "run"},
		"artifacts":   {`artifacts = ["bin/x"]`, "artifacts"},
		"lifecycle":   {`lifecycle = "http://127.0.0.1:1/l"`, "lifecycle"},
		"migrate":     {`migrate = ["./m"]`, "migrate"},
		"exclusive":   {"exclusive = true", "exclusive"},
		"abs compose": {`compose = "/etc/compose.yaml"`, "compose"},
		"up compose":  {`compose = "../compose.yaml"`, "compose"},
		"bad image":   {`image = "Bad Image"`, "image"},
	} {
		if _, err := Parse("/h", dockerGood+tc.line+"\n"); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	for _, line := range []string{`compose = "compose.yaml"`, `image = "x"`} {
		if _, err := Parse("/h", strings.Replace(good, "boot = true", "boot = true\n"+line, 1)); err == nil || !strings.Contains(err.Error(), "docker") {
			t.Errorf("host with %s: err = %v, want a docker-only complaint", line, err)
		}
	}
	if _, err := Parse("/h", withLine("way", `way = "podman"`)); err == nil || !strings.Contains(err.Error(), "host or docker") {
		t.Errorf("unknown way: %v", err)
	}
}
