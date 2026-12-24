package schema

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// D-602: the weekly docker image prune is a dry run by default (apply off),
// every 7 days; runtime.toml turns it on and sets the interval, range checked.
// test:docker-prune-config
func TestDockerPruneConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	d := e.Runtime.Docker
	if err != nil || d.Apply || d.Interval.D() != 7*24*time.Hour {
		t.Fatalf("defaults: %+v, %v; want dry run every 7d", d, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	b, _ := os.ReadFile(p)
	os.WriteFile(p, append(b, []byte("[docker_prune]\napply = true\ninterval = \"48h\"\n")...), 0o600)
	e, err = Load(home)
	d = e.Runtime.Docker
	if err != nil || !d.Apply || d.Interval.D() != 48*time.Hour {
		t.Fatalf("from the file: %+v, %v", d, err)
	}
	for _, bad := range []string{"interval = \"10m\"", "interval = \"4000h\""} {
		writeOwner(t, home, nil)
		b, _ := os.ReadFile(p)
		os.WriteFile(p, append(b, []byte("[docker_prune]\n"+bad+"\n")...), 0o600)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "docker_prune.interval") {
			t.Errorf("%s: %v, want a docker_prune.interval error", bad, err)
		}
	}
}
