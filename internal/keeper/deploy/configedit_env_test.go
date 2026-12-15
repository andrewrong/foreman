package deploy

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:config-edit-inline-env-applied-through-keeper (D-460): a service whose
// env is one inline table is proposed a new env key, the owner taps apply, and
// the written services.toml holds a standalone env section with the old keys
// and the new one; the service restarts and the audit shows the whole path.
func TestConfigEditInlineEnvAppliedThroughKeeper(t *testing.T) {
	t.Parallel()
	inline := strings.Replace(editServicesTOML, "[services.svc.env]\nGREETING = \"hello\" # kept\n", "", 1)
	inline = strings.Replace(inline, "settle_ok = 2\n", "settle_ok = 2\nenv = { GREETING = \"hello\", DSN_OPTS = \"a=b&c=d, e\" }  # inline\n", 1)
	r, k, owner, s, path := editRigWith(t, inline)
	pid0, _ := r.sup.Running(s.Name)
	propose(t, r, "ce-9", services.Edit{Key: "env.MODE", Value: "fast"})
	poll(t, k)
	if got := testkit.ReadFile(t, path); got != inline {
		t.Fatalf("file changed before the owner answered:\n%s", got)
	}
	owner.set(func() { owner.answers["keeper-config-ce-9"] = "apply" })
	poll(t, k)
	want := strings.Replace(inline, "env = { GREETING = \"hello\", DSN_OPTS = \"a=b&c=d, e\" }  # inline\n",
		"\n[services.svc.env]  # inline\nGREETING = \"hello\"\nDSN_OPTS = \"a=b&c=d, e\"\nMODE = \"fast\"\n", 1)
	if got := testkit.ReadFile(t, path); got != want {
		t.Fatalf("file after apply:\n%s\nwant:\n%s", got, want)
	}
	if got := testkit.ReadFile(t, filepath.Join(r.home, "keeper", "configedits", "backups", "ce-9-services.toml")); got != inline {
		t.Fatalf("backup:\n%s", got)
	}
	if pid, up := r.sup.Running(s.Name); !up || pid == pid0 {
		t.Fatalf("service not restarted (up %v pid %d was %d)", up, pid, pid0)
	}
	if ph, out, _ := configedit.Outcome(r.home, "ce-9"); ph != "done" || out != "applied" {
		t.Fatalf("state %q %q", ph, out)
	}
}
