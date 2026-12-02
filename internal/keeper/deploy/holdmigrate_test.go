package deploy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

func optionIDs(a ask.Ask) string {
	var ids []string
	for _, o := range a.Options {
		ids = append(ids, o.ID)
	}
	return strings.Join(ids, ",")
}

func pollN(t *testing.T, k *Keeper, n int) {
	t.Helper()
	for range n {
		if err := k.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
}

// test:keeper-migrate-check-gates-manual-deploy (D-227): the owner's own deploy
// (a command or the tap on a hold) runs migrate_check too; a failing check
// stops the switch and holds the deploy again.
func TestKeeperMigrateCheckGatesManualDeploy(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", func(s *services.Service) { s.MigrateCheck = []string{"sh", "-c", "exit 1"} })
	r.commit("ok")
	res := one(t, r.dep.Deploy(context.Background(), []*services.Service{s}, "", true))
	if res.Result == ResultOK || !res.Hold || CurrentSHA(s) != "" {
		t.Fatalf("manual deploy went past a failing migrate_check: %+v", res)
	}
}

// test:keeper-hold-answer-migrates-then-checks (D-227): with migrate declared,
// the tap on "deploy" runs the migration, then the check, then switches; a
// failing migration leaves the service as it is and asks again.
func TestKeeperHoldAnswerMigratesThenChecks(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	dir := t.TempDir()
	trace, fail, done := filepath.Join(dir, "trace"), filepath.Join(dir, "fail"), filepath.Join(dir, "done")
	s := r.service("svc", func(s *services.Service) {
		s.Migrate = []string{"sh", "-c", `test ! -e ` + fail + ` && (readlink "$KEEPER_SERVICE_DIR/current" || echo none) >> ` + trace + ` && touch ` + done}
		s.MigrateCheck = []string{"sh", "-c", "test -e " + done + " && echo check >> " + trace}
	})
	k, owner := newKeeper(r, s)
	sha := r.commit("ok")
	if err := os.WriteFile(fail, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	k.openHold(s, "r1", "命中 deploy_hold_paths")
	pollN(t, k, 1)
	first := owner.asked()[0]
	if optionIDs(first) != "deploy,wait" || !strings.Contains(first.Options[0].Effect, "先执行数据库迁移") {
		t.Fatalf("options: %+v", first.Options)
	}

	// Tap deploy while the migration fails: not switched, asked again.
	owner.set(func() { owner.answers[first.ID] = "deploy" })
	pollN(t, k, 2)
	if CurrentSHA(s) != "" || len(owner.asked()) != 2 {
		t.Fatalf("current %q, asks %d: a failing migration must leave the deploy held", CurrentSHA(s), len(owner.asked()))
	}

	// The cause is fixed: the next tap migrates, checks, switches.
	_ = os.Remove(fail)
	second := owner.asked()[1]
	owner.set(func() { owner.answers[second.ID] = "deploy" })
	pollN(t, k, 1)
	if CurrentSHA(s) != sha {
		t.Fatalf("current %q, want %s", CurrentSHA(s), sha)
	}
	raw, _ := os.ReadFile(trace)
	if got := strings.Fields(string(raw)); len(got) != 2 || got[0] != "none" || got[1] != "check" {
		t.Fatalf("trace %q: want the migration before the switch, then the check", raw)
	}
}

// test:keeper-hold-without-migrate-rechecks (D-227): without migrate the hold
// has no option that deploys on the owner's word; "recheck" runs migrate_check
// and a failing one holds again.
func TestKeeperHoldWithoutMigrateRechecks(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	flag := filepath.Join(t.TempDir(), "migrated")
	s := r.service("svc", func(s *services.Service) { s.MigrateCheck = []string{"test", "-e", flag} })
	k, owner := newKeeper(r, s)
	sha := r.commit("ok")
	k.openHold(s, "r1", "migrate_check 未通过")
	pollN(t, k, 1)
	first := owner.asked()[0]
	if optionIDs(first) != "recheck,wait" {
		t.Fatalf("options %s: a hold without migrate must not offer to deploy on the owner's word", optionIDs(first))
	}
	if err := first.Validate(); err != nil {
		t.Fatal(err)
	}

	owner.set(func() { owner.answers[first.ID] = "recheck" })
	pollN(t, k, 2)
	if CurrentSHA(s) != "" || len(owner.asked()) != 2 {
		t.Fatalf("current %q, asks %d: the migration was not run, the check must keep the deploy held", CurrentSHA(s), len(owner.asked()))
	}

	if err := os.WriteFile(flag, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := owner.asked()[1]
	owner.set(func() { owner.answers[second.ID] = "recheck" })
	pollN(t, k, 1)
	if CurrentSHA(s) != sha {
		t.Fatalf("current %q, want %s once the check passes", CurrentSHA(s), sha)
	}
}

// A service with neither migrate nor migrate_check has nothing to verify; the
// option says so and names the owner's responsibility.
func TestKeeperHoldAskWithoutAnyCheckSaysSo(t *testing.T) {
	t.Parallel()
	a := HoldAsk(&services.Service{Name: "svc"}, "r1", "命中 deploy_hold_paths")
	if err := a.Validate(); err != nil || optionIDs(a) != "deploy,wait" || !strings.Contains(a.Options[0].Label, "我已执行迁移") {
		t.Fatalf("%v %+v", err, a.Options)
	}
}
