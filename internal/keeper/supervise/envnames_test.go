package supervise

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// test:keeper-env-has-no-crew-aliases (D-619): the environment of a host
// service carries the KEEPER_* names and no CREW_* alias.
func TestKeeperEnvHasNoCrewAliases(t *testing.T) {
	sp := spec(t, "svc", "")
	fifo := filepath.Join(t.TempDir(), "env")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	sp.Run = []string{"sh", "-c", `env > "$0"`, fifo}
	sup, _, _ := newSup()
	sup.SecretsDir = "/secrets"
	if err := sup.Start(sp, false); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(fifo) // blocks until the service has written its env
	if err != nil {
		t.Fatal(err)
	}
	env := string(b)
	for _, want := range []string{"KEEPER_SERVICE=svc", "KEEPER_SERVICE_DIR=" + sp.Dir, "KEEPER_SECRETS=/secrets"} {
		if !strings.Contains(env, want+"\n") {
			t.Errorf("service env lacks %s", want)
		}
	}
	for _, name := range []string{"CREW_IMAGE=", "CREW_SERVICE_DIR=", "CREW_SECRETS=", "CREW_SERVICE="} {
		if strings.Contains(env, name) {
			t.Errorf("service env still has %s", name)
		}
	}
}
