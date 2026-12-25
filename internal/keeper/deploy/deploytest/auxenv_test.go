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
// and the CREW_* aliases can go.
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
