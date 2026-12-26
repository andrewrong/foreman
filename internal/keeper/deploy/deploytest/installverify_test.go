package deploytest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

func (r *installRig) status() string {
	return deploy.StatusText(r.Home, map[string]*services.Service{"tool": r.S}, "")
}

// test:install-verify-runs-check (D-477): a good install runs the declared
// verify command against the installed files, and status shows the installed
// version with the passing verify result.
func TestInstallVerifyRunsCheck(t *testing.T) {
	t.Parallel()
	r := newInstallRigWith(t, "", "")
	r.S.Verify = []string{"grep", "-q", "ok", filepath.Join(r.Dir, "mode")}
	sha := r.Commit("ok")
	res := r.Deploy(r.S)
	if res.Result != deploy.ResultOK {
		t.Fatalf("deploy: %+v", res)
	}
	if st := r.status(); !strings.Contains(st, sha[:7]) || !strings.Contains(st, "已安装") || !strings.Contains(st, "验证通过") {
		t.Fatalf("status: %s", st)
	}
}

// test:install-verify-failure-restores-previous (D-477): a verify that fails
// puts the previous release's files back in install_dir, keeps current on the
// previous commit, records the failed commit, tells the owner in Chinese and
// shows the failure (with the failed commit) in status; a later good commit
// installs again.
func TestInstallVerifyFailureRestoresPrevious(t *testing.T) {
	t.Parallel()
	r := newInstallRigWith(t, "", "")
	r.S.Verify = []string{"grep", "-q", "ok", filepath.Join(r.Dir, "mode")}
	good := r.Commit("ok")
	r.request(deploy.Request{Service: "tool", Manual: true})
	bad := r.Commit("bad")
	res := r.Deploy(r.S)
	if res.Result != deploy.ResultFailed || !res.NotSwitched || !strings.Contains(res.Detail, "验证") || !strings.Contains(res.Detail, "已恢复旧版本") {
		t.Fatalf("failing verify: %+v", res)
	}
	if got := r.installed("mode"); got != "ok\n" || deploy.CurrentSHA(r.S) != good {
		t.Fatalf("mode %q, current %s: the previous install was not restored", got, deploy.CurrentSHA(r.S))
	}
	if ents, _ := os.ReadDir(r.Dir); len(ents) != 2 {
		t.Fatalf("install_dir has stray files: %v", ents)
	}
	recs := deploy.Records(r.S)
	if last := recs[len(recs)-1]; last.To != bad || last.Result != deploy.ResultFailed {
		t.Fatalf("records: %+v", recs)
	}
	if n := r.Notices(); !strings.Contains(n, "部署失败") || !strings.Contains(n, "验证") {
		t.Fatalf("owner not told: %q", n)
	}
	if st := r.status(); !strings.Contains(st, "验证失败") || !strings.Contains(st, bad[:7]) || !strings.Contains(st, good[:7]) {
		t.Fatalf("status: %s", st)
	}
	r.Commit("ok again")
	if res := r.Deploy(r.S); res.Result != deploy.ResultOK || !strings.Contains(r.status(), "验证通过") {
		t.Fatalf("recovery: %+v %s", res, r.status())
	}
}

// test:install-verify-default-checks-executable (D-477): without a verify
// command the installed files must exist and be executable; a build that
// leaves an artifact non-executable fails and restores the old install, while
// an install_modes entry without exec bits declares a data file and passes.
func TestInstallVerifyDefaultChecksExecutable(t *testing.T) {
	t.Parallel()
	r := newInstallRig(t, "grep -q noexec mode && chmod 644 app.sh; echo b >> $COUNTER")
	good := r.Commit("ok")
	r.request(deploy.Request{Service: "tool", Manual: true})
	r.Commit("noexec")
	res := r.Deploy(r.S)
	if res.Result != deploy.ResultFailed || !strings.Contains(res.Detail, "app.sh") || !strings.Contains(res.Detail, "可执行") {
		t.Fatalf("non-executable artifact: %+v", res)
	}
	if fi, err := os.Stat(filepath.Join(r.Dir, "app.sh")); err != nil || fi.Mode().Perm() != 0o755 || r.installed("mode") != "ok\n" || deploy.CurrentSHA(r.S) != good {
		t.Fatalf("old install not restored: %v %v", fi, err)
	}

	d := newInstallRigWith(t, "grep -q noexec mode && chmod 644 app.sh; echo b >> $COUNTER", "install_modes = { \"app.sh\" = \"0644\" }\n")
	d.Commit("ok")
	if res := d.Deploy(d.S); res.Result != deploy.ResultOK {
		t.Fatalf("declared data file: %+v", res)
	}
}

// test:install-verify-timeout (D-477): a verify command that does not finish
// within the timeout (on the keeper's clock) fails the install like any other
// verify failure.
func TestInstallVerifyTimeout(t *testing.T) {
	t.Parallel()
	r := newInstallRigWith(t, "", "")
	r.S.Verify = []string{"sleep", "600"}
	r.Commit("ok")
	done := make(chan deploy.Result)
	go func() { done <- r.Deploy(r.S) }()
	r.Clk.BlockUntil(1)
	r.Clk.Advance(services.InstallVerifyTimeout)
	if res := <-done; res.Result != deploy.ResultFailed || !strings.Contains(res.Detail, "超过") {
		t.Fatalf("hung verify: %+v", res)
	}
}

// test:install-verify-first-install-no-previous (D-477): with no previous
// release there is nothing to restore; the failure says so instead of claiming
// a restore.
func TestInstallVerifyFirstInstallNoPrevious(t *testing.T) {
	t.Parallel()
	r := newInstallRigWith(t, "", "")
	r.S.Verify = []string{"grep", "-q", "ok", filepath.Join(r.Dir, "mode")}
	r.Commit("bad")
	res := r.Deploy(r.S)
	if res.Result != deploy.ResultFailed || !strings.Contains(res.Detail, "没有旧版本可恢复") || strings.Contains(res.Detail, "已恢复") {
		t.Fatalf("first install: %+v", res)
	}
}
