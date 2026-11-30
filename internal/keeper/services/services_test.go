package services

import (
	"strings"
	"testing"
	"time"
)

const good = `
[services.serve]
way = "host"
repo = "acme/tool"
build = ["make", "build"]
artifacts = ["bin/tool", "web/dist"]
run = ["./bin/tool", "serve"]
health = "http://127.0.0.1:8080/health"
boot = true
deploy = "auto"
deploy_paths = ["cmd/**", "go.mod"]
deploy_hold_paths = ["db/migrations/"]
settle_wait = "1m"
share_build = true
[services.serve.env]
MODE = "prod"
`

// withLine replaces the line starting with key in good by line.
func withLine(key, line string) string {
	lines := strings.Split(good, "\n")
	for i, l := range lines {
		if strings.HasPrefix(l, key+" ") {
			lines[i] = line
		}
	}
	return strings.Join(lines, "\n")
}

func TestServicesParse(t *testing.T) {
	t.Parallel()
	got, err := Parse("/h", good)
	if err != nil {
		t.Fatal(err)
	}
	s := got["serve"]
	if s.SettleWait != time.Minute || s.SettleEvery != DefaultSettleEvery || s.SettleOK != 3 || s.Keep != 5 {
		t.Fatalf("defaults: %+v", s)
	}
	if s.Dir != "/h/services/serve" || s.Env["MODE"] != "prod" || !s.ShareBuild {
		t.Fatalf("fields: %+v", s)
	}
}

func TestServicesRejects(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ text, want string }{
		"unknown key": {strings.Replace(good, "boot = true", "bogus = 1", 1), "unknown key"},
		"docker":      {withLine("way", `way = "docker"`), "only host"},
		"remote":      {withLine("health", `health = "http://example.com/h"`), "127.0.0.1"},
		"abs":         {withLine("artifacts", `artifacts = ["/usr/bin/x"]`), "relative path"},
		"deploy":      {withLine("deploy", `deploy = "maybe"`), "auto or owner"},
	} {
		if _, err := Parse("/h", tc.text); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

// test:services-lifecycle-validated (D-140): lifecycle is an optional loopback
// http URL, and a service that declares it does not also declare busy_check.
func TestServicesLifecycleValidated(t *testing.T) {
	t.Parallel()
	ok := strings.Replace(good, "boot = true", `boot = true
lifecycle = "http://127.0.0.1:8080/lifecycle"`, 1)
	all, err := Parse("/h", ok)
	if err != nil || all["serve"].Lifecycle != "http://127.0.0.1:8080/lifecycle" {
		t.Fatalf("valid lifecycle: %v %+v", err, all["serve"])
	}
	for name, tc := range map[string]struct{ line, want string }{
		"remote":    {`lifecycle = "http://example.com/lifecycle"`, "127.0.0.1"},
		"https":     {`lifecycle = "https://127.0.0.1/lifecycle"`, "http URL"},
		"busy both": {"lifecycle = \"http://localhost:1/l\"\nbusy_check = [\"./bin/idle\"]", "exclusive"},
	} {
		if _, err := Parse("/h", strings.Replace(good, "boot = true", "boot = true\n"+tc.line, 1)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestServicesDecide(t *testing.T) {
	t.Parallel()
	all, err := Parse("/h", good)
	if err != nil {
		t.Fatal(err)
	}
	s := all["serve"]
	for _, tc := range []struct {
		files []string
		want  Decision
	}{
		{[]string{"cmd/tool/main.go"}, Auto},
		{[]string{"go.mod"}, Auto},
		{[]string{"README.md"}, Skip},
		{[]string{"cmd/tool/main.go", "db/migrations/001.sql"}, Hold},
	} {
		if got, _ := s.Decide(tc.files); got != tc.want {
			t.Errorf("%v: got %v, want %v", tc.files, got, tc.want)
		}
	}
	s.Deploy = "owner"
	if got, _ := s.Decide([]string{"cmd/x.go"}); got != Skip {
		t.Error("deploy=owner must never auto deploy")
	}
}

func TestServicesCrewFields(t *testing.T) {
	t.Parallel()
	text := strings.Replace(good, "boot = true", `boot = true
migrate_check = ["./bin/tool", "migrate", "--check"]
restart_unhealthy = "10m"`, 1)
	all, err := Parse("/h", text)
	if err != nil {
		t.Fatal(err)
	}
	if s := all["serve"]; len(s.MigrateCheck) != 3 || s.RestartUnhealthy != 10*time.Minute {
		t.Fatalf("%+v", s)
	}
	// Keys of crew's file that keeper does not take stay refused.
	for _, key := range []string{`why = "x"`, `beat = "1m"`, `open_ports = [1]`, `secrets = ["a"]`, `absent = true`} {
		if _, err := Parse("/h", strings.Replace(good, "boot = true", key, 1)); err == nil || !strings.Contains(err.Error(), "unknown key") {
			t.Errorf("%s: err = %v", key, err)
		}
	}
}
