package deploy

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/services"
)

// rejectConfig is a fake release binary invocation: it records which release
// was asked and answers with err.
type rejectConfig struct {
	asked []string
	err   error
}

func (c *rejectConfig) check(_ context.Context, release string) error {
	c.asked = append(c.asked, release)
	return c.err
}

// twoGood deploys v1 then v2 (so v1 is prev_good), both healthy.
func twoGood(t *testing.T, r *rig, s *services.Service) (string, string) {
	t.Helper()
	ctx := context.Background()
	v1 := r.commit("ok")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("v1: %+v", res)
	}
	v2 := r.commit("ok", "n2")
	if res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", true)); res.Result != ResultOK {
		t.Fatalf("v2: %+v", res)
	}
	return v1, v2
}

// test:keeper-refuses-rollback-to-config-rejecting-release (D-307): a failed
// deploy is not rolled back to a release that rejects the live config; the
// service stays on the failed release, stopped, and the owner is told why.
func TestKeeperRefusesRollbackToConfigRejectingRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	chk := &rejectConfig{err: errors.New("unknown field draft.wiring_modules")}
	r.dep.ConfigCheck = map[string]func(context.Context, string) error{"svc": chk.check}
	ctx := context.Background()
	good := r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	bad := r.commit("sick")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result == ResultRolledBack || CurrentSHA(s) != bad {
		t.Fatalf("rolled back to a release that rejects the config: %+v current %s", res, CurrentSHA(s))
	}
	if len(chk.asked) != 1 || chk.asked[0] != filepath.Join(s.Dir, "releases", good) {
		t.Fatalf("config check asked of %v, want the rollback target", chk.asked)
	}
	if _, up := r.sup.Running("svc"); up {
		t.Fatal("service restarted on a release that was not checked")
	}
	n := r.notices()
	if !strings.Contains(n, "回滚被拒绝") || !strings.Contains(n, "unknown field draft.wiring_modules") || !strings.Contains(n, short(good)) {
		t.Fatalf("owner notice lacks refusal and reason: %q", n)
	}
}

// test:keeper-rolls-back-when-release-accepts-config (D-307): the guard does
// not stop a rollback to a release that accepts the config.
func TestKeeperRollsBackWhenReleaseAcceptsConfig(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	chk := &rejectConfig{}
	r.dep.ConfigCheck = map[string]func(context.Context, string) error{"svc": chk.check}
	ctx := context.Background()
	good := r.commit("ok")
	r.dep.Deploy(ctx, []*services.Service{s}, "", true)
	r.commit("sick")
	res := one(t, r.dep.Deploy(ctx, []*services.Service{s}, "", false))
	if res.Result != ResultRolledBack || CurrentSHA(s) != good || len(chk.asked) != 1 {
		t.Fatalf("%+v current %s asked %v", res, CurrentSHA(s), chk.asked)
	}
}

// test:keeper-refuses-restart-rollback-to-config-rejecting-release (D-307):
// the rollback after an unhealthy restart is guarded the same way.
func TestKeeperRefusesRestartRollbackToConfigRejectingRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := r.service("svc", nil)
	v1, v2 := twoGood(t, r, s)
	chk := &rejectConfig{err: errors.New("bad section")}
	r.dep.ConfigCheck = map[string]func(context.Context, string) error{"svc": chk.check}
	if err := os.WriteFile(filepath.Join(s.Dir, "current", "bin", "mode"), []byte("sick\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := r.dep.Restart(context.Background(), s)
	if res.Result == ResultRolledBack || CurrentSHA(s) != v2 {
		t.Fatalf("%+v current %s", res, CurrentSHA(s))
	}
	if len(chk.asked) != 1 || !strings.HasSuffix(chk.asked[0], v1) {
		t.Fatalf("asked %v", chk.asked)
	}
	if n := r.notices(); !strings.Contains(n, "回滚被拒绝") || !strings.Contains(n, "bad section") {
		t.Fatalf("notice: %q", n)
	}
}

// test:keeper-reexec-refused-when-release-rejects-config (D-307): the keeper
// does not exec a binary whose release rejects the live config; it keeps
// running, tells the owner once, and execs once the config is accepted.
func TestKeeperReexecRefusedWhenReleaseRejectsConfig(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	bin := filepath.Join(t.TempDir(), "foreman")
	if err := os.WriteFile(bin, []byte("v1"), 0o755); err != nil {
		t.Fatal(err)
	}
	k, owner := newKeeper(r)
	var execed, asked []string
	verdict := errors.New("config: unknown key draft")
	k.SelfBin, k.Reexec = bin, func(p string) error { execed = append(execed, p); return nil }
	k.ConfigCheck = func(_ context.Context, b string) error { asked = append(asked, b); return verdict }
	k.selfID = fileID(bin)
	if err := os.WriteFile(bin, []byte("old release"), 0o755); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := k.Poll(context.Background()); err != nil {
			t.Fatalf("poll must keep the keeper running: %v", err)
		}
	}
	if len(execed) != 0 || len(asked) != 3 || asked[0] != bin {
		t.Fatalf("execed %v asked %v", execed, asked)
	}
	got := strings.Join(owner.notices, "\n")
	if strings.Count(got, "config: unknown key draft") != 1 || !strings.Contains(got, "拒绝") {
		t.Fatalf("the refusal must be told once with its reason: %q", got)
	}
	verdict = nil
	if err := k.Poll(context.Background()); err != nil || len(execed) != 1 || execed[0] != bin {
		t.Fatalf("not exec'd after the config was accepted: %v %v", execed, err)
	}
}

// test:keeper-self-config-check-runs-release-binary (D-307): the self hook
// runs <release>/bin/foreman config check with FOREMAN_HOME; a non-zero exit
// refuses; a binary without the subcommand (usage, exit 2) is unverifiable.
func TestKeeperSelfConfigCheckRunsReleaseBinary(t *testing.T) {
	t.Parallel()
	r := newRig(t)
	s := Self(r.home, "acme/foreman", "127.0.0.1:1")
	SelfHooks(r.dep, s)
	rel := t.TempDir()
	writeBin := func(body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(rel, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(rel, "bin", "foreman")
		_ = os.Remove(p)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	chk := r.dep.ConfigCheck[SelfName]
	writeBin("#!/bin/sh\n[ \"$1 $2\" = \"config check\" ] && [ \"$FOREMAN_HOME\" = \"" + r.home + "\" ] || exit 2\n")
	if err := chk(context.Background(), rel); err != nil {
		t.Fatalf("accepting release refused: %v", err)
	}
	writeBin("#!/bin/sh\necho 'unknown key draft' >&2\nexit 1\n")
	if err := chk(context.Background(), rel); err == nil || !strings.Contains(err.Error(), "unknown key draft") {
		t.Fatalf("rejecting release accepted or reason lost: %v", err)
	}
	writeBin("#!/bin/sh\necho usage >&2\nexit 2\n")
	if err := chk(context.Background(), rel); !errors.Is(err, ErrConfigUnverifiable) {
		t.Fatalf("release without the subcommand must be unverifiable, not rejecting: %v", err)
	}
}
