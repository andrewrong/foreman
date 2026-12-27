package services

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// D-650: the ports of the live services are those of services.toml (health and
// tailnet) and of the configured addresses; an unreadable file is an error.
func TestLoopbackPortsOfLiveServices(t *testing.T) {
	home := t.TempDir()
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"services.toml": `
[services.web]
way = "host"
repo = "acme/web"
build = ["true"]
artifacts = ["bin"]
run = ["./bin/web"]
health = "http://127.0.0.1:19001/healthz"
[services.web.tailnet]
on = true
port = 19002
`})
	got, err := LoopbackPorts(home, []string{"127.0.0.1:19003", "http://localhost:19004/x", "[::1]:19005"})
	slices.Sort(got)
	if err != nil || !slices.Equal(slices.Compact(got), []int{19001, 19002, 19003, 19004, 19005}) {
		t.Errorf("ports %v, err %v", got, err)
	}
	if _, err := LoopbackPorts(home, []string{"nonsense"}); err == nil {
		t.Error("accepted an address without a port")
	}
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"services.toml": "[services.web\n"})
	if _, err := LoopbackPorts(home, nil); err == nil {
		t.Error("accepted a broken services.toml")
	}
}
