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
		"podman":      {withLine("way", `way = "podman"`), "host or docker"},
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

const projectService = `
[services.sched]
way = "host"
repo = "acme/tool"
build = ["make"]
artifacts = ["bin/tool"]
run = ["./bin/tool"]
health = "http://127.0.0.1:8080/health"
deploy = "auto"
deploy_paths = ["cmd/", "internal/", "migrations/"]
busy_check = ["./bin/tool", "busy"]
busy_exit = [1, 75]
busy_max = "6h"
stop_grace = "60s"
ci_workflows = ["checks", "ci-go"]
migrate = ["./bin/tool", "migrate"]
migrate_paths = ["migrations/"]
migrate_timeout = "5m"
deploy_window = "22:00-06:00"
deploy_zone = "UTC"
exclusive = true
`

// test:services-project-deploy-keys (D-171): the optional keys of a project's
// own services are read, defaulted and validated.
func TestServicesProjectDeployKeys(t *testing.T) {
	t.Parallel()
	got, err := Parse("/h", projectService)
	if err != nil {
		t.Fatal(err)
	}
	s := got["sched"]
	if s.StopGrace != time.Minute || s.BusyMax != 6*time.Hour || s.MigrateTimeout != 5*time.Minute || !s.Exclusive || len(s.CIWorkflows) != 2 {
		t.Fatalf("fields: %+v", s)
	}
	if codes := s.BusyCodes(); len(codes) != 2 || codes[0] != 1 {
		t.Fatalf("busy codes %v", codes)
	}
	plain, err := Parse("/h", good)
	if err != nil {
		t.Fatal(err)
	}
	p := plain["serve"]
	if p.StopGrace != 0 || p.BusyMax != DefaultBusyMax || p.BusyCodes()[0] != BusyExitDefault || !p.InWindow(time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)) {
		t.Fatalf("defaults: %+v", p)
	}
	for name, tc := range map[string]struct{ from, to, want string }{
		"busy_exit alone":    {"busy_check = [\"./bin/tool\", \"busy\"]\n", "", "need busy_check"},
		"migrate paths":      {"migrate = [\"./bin/tool\", \"migrate\"]\n", "", "need migrate"},
		"migrate and hold":   {"exclusive = true", "exclusive = true\ndeploy_hold_paths = [\"migrations/\"]", "exclusive"},
		"bad window":         {"22:00-06:00", "22:00", "deploy_window"},
		"empty window":       {"22:00-06:00", "07:00-07:00", "empty"},
		"bad zone":           {"UTC", "Nowhere/City", "deploy_zone"},
		"bad busy exit":      {"[1, 75]", "[0]", "busy_exit"},
		"exclusive no check": {"health = \"http://127.0.0.1:8080/health\"\n", "", "exclusive needs health"},
	} {
		if _, err := Parse("/h", strings.Replace(projectService, tc.from, tc.to, 1)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

func TestServicesDeployWindowCrossesMidnight(t *testing.T) {
	t.Parallel()
	got, err := Parse("/h", projectService)
	if err != nil {
		t.Fatal(err)
	}
	s := got["sched"]
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	for _, tc := range []struct {
		t  time.Time
		in bool
	}{{at(21, 59), false}, {at(22, 0), true}, {at(23, 59), true}, {at(0, 0), true}, {at(5, 59), true}, {at(6, 0), false}, {at(12, 0), false}} {
		if s.InWindow(tc.t) != tc.in {
			t.Errorf("%s: in window = %v, want %v", tc.t.Format("15:04"), !tc.in, tc.in)
		}
	}
}

// test:services-window-text-open-time (D-437, D-639): the window as shown to the
// owner names its zone and its next opening in the clock's (local) zone; a
// window without a zone is in local time.
func TestServicesWindowTextOpenTime(t *testing.T) {
	t.Parallel()
	local := time.FixedZone("+08", 8*3600)
	at := func(h, m int) time.Time { return time.Date(2026, 12, 14, h, m, 0, 0, local) }
	for _, tc := range []struct {
		window, zone string
		now          time.Time
		want         string
	}{
		{"16:30-09:00", "America/New_York", at(23, 50), "16:30-09:00 America/New_York，本地 05:30 开"},
		{"22:00-06:00", "UTC", at(10, 0), "22:00-06:00 UTC，本地 06:00 开"},
		// no zone: the window is in the host's time.Local, so "now" is in it too
		// and the answer does not depend on the machine's zone.
		{"22:00-06:00", "", time.Date(2026, 12, 14, 10, 0, 0, 0, time.Local), "22:00-06:00（本地时区），本地 22:00 开"},
		// New York DST (D-639): the fall-back hour reopens the window at 01:00
		// EST; 02:30 does not exist on the spring day, so it opens at 03:00 EDT.
		{"23:00-01:30", "America/New_York", time.Date(2026, 11, 1, 13, 44, 0, 0, local), "23:00-01:30 America/New_York，本地 14:00 开"},
		{"02:30-04:00", "America/New_York", time.Date(2027, 3, 13, 17, 5, 0, 0, local), "02:30-04:00 America/New_York，本地 15:00 开"},
	} {
		toml := strings.Replace(projectService, `deploy_zone = "UTC"`, `deploy_zone = "`+tc.zone+`"`, 1)
		if tc.zone == "" {
			toml = strings.Replace(projectService, `deploy_zone = "UTC"`, "", 1)
		}
		toml = strings.Replace(toml, `"22:00-06:00"`, `"`+tc.window+`"`, 1)
		got, err := Parse("/h", toml)
		if err != nil {
			t.Fatal(err)
		}
		if text := got["sched"].WindowText(tc.now); text != tc.want {
			t.Errorf("%s %s: %q, want %q", tc.window, tc.zone, text, tc.want)
		}
	}
}

// test:services-window-start (D-438, D-639): inside the window it is the latest
// opening, outside the next one; a service with no window has none.
func TestServicesWindowStart(t *testing.T) {
	t.Parallel()
	got, err := Parse("/h", projectService) // 22:00-06:00 UTC
	if err != nil {
		t.Fatal(err)
	}
	s := got["sched"]
	utc := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, time.UTC) }
	local := time.FixedZone("+08", 8*3600)
	newYork := func(window string) *Service {
		toml := strings.Replace(projectService, `deploy_zone = "UTC"`, `deploy_zone = "America/New_York"`, 1)
		got, err := Parse("/h", strings.Replace(toml, `"22:00-06:00"`, `"`+window+`"`, 1))
		if err != nil {
			t.Fatal(err)
		}
		return got["sched"]
	}
	for _, tc := range []struct {
		name       string
		now, start time.Time
		window     string // in New York; empty: the 22:00-06:00 UTC of s
	}{
		// New York DST (D-639), the same two moments as the window text above
		{name: "fall back reopens", window: "23:00-01:30", now: time.Date(2026, 11, 1, 5, 44, 0, 0, time.UTC), start: time.Date(2026, 11, 1, 6, 0, 0, 0, time.UTC)},
		{name: "spring skips the start", window: "02:30-04:00", now: time.Date(2027, 3, 13, 9, 5, 0, 0, time.UTC), start: time.Date(2027, 3, 14, 7, 0, 0, 0, time.UTC)},
		{name: "outside, before tonight", now: utc(14, 10, 0), start: utc(14, 22, 0)},
		{name: "outside, just after close", now: utc(14, 6, 0), start: utc(14, 22, 0)},
		{name: "inside, same evening", now: utc(14, 23, 30), start: utc(14, 22, 0)},
		{name: "inside, after midnight", now: utc(15, 2, 0), start: utc(14, 22, 0)},
		{name: "inside at the opening minute", now: utc(14, 22, 0), start: utc(14, 22, 0)},
		{name: "asked in another zone", now: utc(15, 2, 0).In(local), start: utc(14, 22, 0)},
	} {
		svc := s
		if tc.window != "" {
			svc = newYork(tc.window)
		}
		start, ok := svc.WindowStart(tc.now)
		if !ok || !start.Equal(tc.start) {
			t.Errorf("%s: %v %v, want %v", tc.name, start, ok, tc.start)
		}
	}
	if _, ok := (&Service{}).WindowStart(utc(14, 10, 0)); ok {
		t.Error("a service with no window has no opening")
	}
}

func TestServicesAffectedAndMigrationChanged(t *testing.T) {
	t.Parallel()
	got, err := Parse("/h", projectService)
	if err != nil {
		t.Fatal(err)
	}
	s := got["sched"]
	if s.Affected([]string{"docs/a.md"}) || !s.Affected([]string{"internal/x/y.go"}) || !s.Affected([]string{"docs/a.md", "migrations/1.sql"}) {
		t.Fatal("deploy_paths decide whether a change deploys the service")
	}
	if s.MigrationChanged([]string{"internal/x.go"}) || !s.MigrationChanged([]string{"migrations/0077_x.sql"}) {
		t.Fatal("migrate_paths decide whether the migration runs")
	}
	all := &Service{}
	if !all.Affected(nil) || !all.MigrationChanged([]string{"migrations/a.sql"}) {
		t.Fatal("no deploy_paths means every change deploys; the default migrate path is migrations/")
	}
}

// test:keeper-build-pins-refused (D-417): a build argv that sets PATH= or
// GOROOT= is not a config error of the file (the other services still load);
// CheckBuild names the service and the pin.
func TestKeeperBuildPinsRefused(t *testing.T) {
	t.Parallel()
	for _, build := range []string{
		`["/usr/bin/env", "PATH=/m/go/1.27.1/bin:/usr/bin", "/bin/bash", "build.sh"]`,
		`["/usr/bin/env", "GOROOT=/m/go", "make"]`,
	} {
		got, err := Parse("/h", strings.Replace(good, `build = ["make", "build"]`, "build = "+build, 1))
		if err != nil {
			t.Fatalf("a pinned build must not fail the whole file: %v", err)
		}
		err = got["serve"].CheckBuild()
		if err == nil || !strings.Contains(err.Error(), "serve") || !strings.Contains(err.Error(), "mise.toml") ||
			!strings.Contains(err.Error(), "PATH=") && !strings.Contains(err.Error(), "GOROOT=") {
			t.Fatalf("CheckBuild(%s) = %v", build, err)
		}
	}
	got, _ := Parse("/h", good)
	if err := got["serve"].CheckBuild(); err != nil {
		t.Fatalf("a plain build is refused: %v", err)
	}
}
