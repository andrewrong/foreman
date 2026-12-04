package schema

import (
	"bytes"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func captureLog(t *testing.T, level slog.Level) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: level})))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func appendFile(t *testing.T, home, rel, extra string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(home, Dir, rel))
	if err != nil {
		t.Fatal(err)
	}
	write(t, home, rel, string(b)+extra)
}

// Old config files that still carry the planner/rescuer keys of the legacy
// runtime must load; the keys are ignored and one warning names them.
func TestConfigLegacyKeysIgnored(t *testing.T) {
	buf := captureLog(t, slog.LevelWarn)
	home := t.TempDir()
	writeOwner(t, home, map[string]string{})
	appendFile(t, home, RuntimeFile, "[limits]\nplanner_failures = 3\nreq_rescues = 4\n[deadlines]\nrescue = \"45m\"\n")
	appendFile(t, home, RolesFile, "[role.planner]\ntimeout = \"40m\"\nmodel = \"opus\"\n[role.rescuer]\ntimeout = \"40m\"\nadvisor = true\nadvisor_model = \"opus\"\n[role.author]\ntimeout = \"60m\"\nmodel = \"sonnet\"\n")

	e, err := Load(home)
	if err != nil {
		t.Fatalf("legacy keys must not fail the load: %v", err)
	}
	for _, n := range []string{"planner", "rescuer", "author"} {
		if _, ok := e.Roles[n]; ok {
			t.Errorf("role %s must not exist in the loaded config", n)
		}
	}
	out := buf.String()
	if got := strings.Count(out, "level=WARN"); got != 1 {
		t.Fatalf("want exactly one warning, got %d:\n%s", got, out)
	}
	for _, k := range []string{"deadlines.rescue", "limits.planner_failures", "limits.req_rescues", "role.planner.timeout", "role.rescuer.advisor_model", "role.author.model"} {
		if !strings.Contains(out, k) {
			t.Errorf("warning does not name %s:\n%s", k, out)
		}
	}
}

// A config without legacy keys logs nothing.
func TestConfigNoLegacyKeysNoWarning(t *testing.T) {
	buf := captureLog(t, slog.LevelDebug)
	home := t.TempDir()
	writeOwner(t, home, map[string]string{})
	if _, err := Load(home); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != 0 {
		t.Errorf("unexpected log output: %s", buf.String())
	}
}
