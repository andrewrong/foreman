package deploytest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// test:keeper-aux-commands-get-service-env (D-616): migrate, migrate_check and
// busy_check receive the same KEEPER_* names as the service itself, secrets
// directory included, so a command can use $KEEPER_SECRETS/$KEEPER_SERVICE.env
// and the CREW_* aliases can go (D-619: they are gone).
func TestKeeperAuxCommandsGetServiceEnv(t *testing.T) {
	t.Parallel()
	r := New(t)
	r.Sup.SecretsDir = filepath.Join(t.TempDir(), "secrets")
	out := t.TempDir()
	dump := func(name string) []string {
		return []string{"sh", "-c", `echo "$KEEPER_SERVICE|$KEEPER_SERVICE_DIR|$KEEPER_SECRETS" > ` + filepath.Join(out, name)}
	}
	s := r.Service("svc", func(s *services.Service) {
		s.Migrate, s.MigrateCheck, s.BusyCheck = dump("migrate"), dump("check"), dump("busy")
	})
	r.Commit("ok")
	if rs := r.Dep.Deploy(context.Background(), []*services.Service{s}, "", false); len(rs) != 1 || rs[0].Result != deploy.ResultOK {
		t.Fatalf("%+v", rs)
	}
	want := "svc|" + s.Dir + "|" + r.Sup.SecretsDir
	for _, name := range []string{"migrate", "check", "busy"} {
		b, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Errorf("%s command did not run: %v", name, err)
			continue
		}
		if got := strings.TrimSpace(string(b)); got != want {
			t.Errorf("%s env = %q, want %q", name, got, want)
		}
	}
}

// test:keeper-env-has-no-crew-aliases (D-619): migrate gets no CREW_* alias of
// the KEEPER_* names.
func TestKeeperAuxEnvHasNoCrewAliases(t *testing.T) {
	t.Parallel()
	r := New(t)
	r.Sup.SecretsDir = filepath.Join(t.TempDir(), "secrets")
	dump := filepath.Join(t.TempDir(), "env")
	s := r.Service("svc", func(s *services.Service) {
		s.Migrate = []string{"sh", "-c", "env > " + dump}
	})
	r.Commit("ok")
	if rs := r.Dep.Deploy(context.Background(), []*services.Service{s}, "", false); len(rs) != 1 || rs[0].Result != deploy.ResultOK {
		t.Fatalf("%+v", rs)
	}
	b, err := os.ReadFile(dump)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CREW_IMAGE=", "CREW_SERVICE_DIR=", "CREW_SECRETS=", "CREW_SERVICE="} {
		if strings.Contains(string(b), name) {
			t.Errorf("migrate env has %s", name)
		}
	}
	if !strings.Contains(string(b), "KEEPER_SECRETS=") {
		t.Errorf("migrate env lacks KEEPER_SECRETS")
	}
}
