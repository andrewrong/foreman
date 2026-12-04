package deploy

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
)

// test:keeper-rolls-back-when-config-unverifiable (D-307): a release without the
// config check subcommand cannot be verified; the rollback goes ahead as before
// and the owner is told the config was not verified.
func TestKeeperRollsBackWhenConfigUnverifiable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	chk := &rejectConfig{err: fmt.Errorf("%w: usage", ErrConfigUnverifiable)}
	r.dep.ConfigCheck = map[string]func(context.Context, string) error{"svc": chk.check}
	ctx := context.Background()
	good := r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	r.commit("sick")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultRolledBack || CurrentSHA(s) != good {
		t.Fatalf("unverifiable target must still be rolled back to: %+v current %s", res, CurrentSHA(s))
	}
	if n := r.notices(); !strings.Contains(n, "无法验证") || !strings.Contains(n, short(good)) {
		t.Fatalf("owner not told the config was not verified: %q", n)
	}
}

// test:keeper-reexec-proceeds-when-config-unverifiable (D-307): same for the
// keeper's own exec: it proceeds and the owner is told.
func TestKeeperReexecProceedsWhenConfigUnverifiable(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	bin := filepath.Join(t.TempDir(), "foreman")
	if err := os.WriteFile(bin, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	k, owner := newKeeper(r)
	var execed []string
	k.SelfBin, k.Reexec = bin, func(p string) error { execed = append(execed, p); return nil }
	k.ConfigCheck = func(context.Context, string) error { return fmt.Errorf("%w: usage", ErrConfigUnverifiable) }
	k.selfID = fileID(bin)
	if err := os.WriteFile(bin, []byte("old release"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := k.Poll(context.Background()); err != nil || len(execed) != 1 {
		t.Fatalf("unverifiable release must still be exec'd: %v %v", execed, err)
	}
	if got := strings.Join(owner.notices, "\n"); !strings.Contains(got, "无法验证") {
		t.Fatalf("owner not told: %q", got)
	}
}

// test:keeper-refused-rollback-not-undone-by-reconcile (D-307): after a refused
// rollback the supervisor's reconcile may retry the failed release (backoff, as
// with no rollback target) but never links or starts the refused one.
func TestKeeperRefusedRollbackNotUndoneByReconcile(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	chk := &rejectConfig{err: errors.New("unknown field draft")}
	r.dep.ConfigCheck = map[string]func(context.Context, string) error{"svc": chk.check}
	ctx := context.Background()
	r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	bad := r.commit("sick")
	r.dep.Deploy(ctx, []*services.Service{s}, "", false)
	for range 3 {
		r.sup.Reconcile(ctx, []supervise.Spec{Spec(s)})
	}
	if CurrentSHA(s) != bad {
		t.Fatalf("reconcile moved current off the failed release: %s", CurrentSHA(s))
	}
	if len(chk.asked) != 1 {
		t.Fatalf("config check re-run or skipped: %v", chk.asked)
	}
}
