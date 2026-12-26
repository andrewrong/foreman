package deploytest

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// installRig is a rig with a way = "install" service declared the way an owner
// writes it in services.toml, a keeper over it, and an install_dir of its own.
type installRig struct {
	*Rig
	S    *services.Service
	K    *deploy.Keeper
	Dir  string // install_dir
	mu   sync.Mutex
	Live []string // commits reported live
}

// newInstallRig declares the service with the given build script ("" omits the
// build); $COUNTER in it is the file the rig counts builds in.
func newInstallRig(t *testing.T, build string) *installRig { return newInstallRigWith(t, build, "") }

// newInstallRigWith adds extra (TOML keys of the service) to the declaration.
func newInstallRigWith(t *testing.T, build, extra string) *installRig {
	t.Helper()
	r := &installRig{Rig: New(t), Dir: filepath.Join(t.TempDir(), "bin")}
	text := fmt.Sprintf("[services.tool]\nway = \"install\"\nrepo = \"acme/app\"\nartifacts = [\"app.sh\", \"mode\"]\ninstall_dir = %q\ndeploy = \"auto\"\n", r.Dir) + extra
	if build != "" {
		text += fmt.Sprintf("build = [\"sh\", \"-c\", %q]\n", strings.ReplaceAll(build, "$COUNTER", r.Counter))
	}
	all, err := services.Parse(r.Home, text)
	if err != nil {
		t.Fatal(err)
	}
	r.S = all["tool"]
	r.Dep.Live = func(_ context.Context, _, commit string, _ []string) ([]string, error) {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.Live = append(r.Live, commit)
		return []string{"first requirement"}, nil
	}
	r.K = &deploy.Keeper{Home: r.Home, Clock: r.Clk, Dep: r.Dep, Sup: r.Sup,
		Services: func() (map[string]*services.Service, error) { return all, nil }, Notify: func(string) {}}
	return r
}

// request drops a request in the keeper's inbox and runs one poll.
func (r *installRig) request(req deploy.Request) {
	r.T.Helper()
	if err := deploy.Enqueue(r.Home, req); err != nil {
		r.T.Fatal(err)
	}
	if err := r.K.Poll(context.Background()); err != nil {
		r.T.Fatal(err)
	}
}

func (r *installRig) installed(name string) string { return Read(filepath.Join(r.Dir, name)) }

// test:install-way-copies-artifacts-atomically (D-458): `foreman deploy` of an
// install service builds the commit and puts its artifacts into install_dir
// with the source modes, replacing a file by rename so that a running
// invocation of the old script keeps a whole file; no temp file is left.
func TestInstallWayCopiesArtifactsAtomically(t *testing.T) {
	t.Parallel()
	r := newInstallRig(t, "echo b >> $COUNTER")
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.Dir, "app.sh"), []byte("#!/bin/sh\necho old\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	running, err := os.Open(filepath.Join(r.Dir, "app.sh")) // an invocation of the old script
	if err != nil {
		t.Fatal(err)
	}
	defer running.Close()
	sha := r.Commit("ok")
	r.request(deploy.Request{Service: "tool", Manual: true})
	if got := r.installed("app.sh"); got != "#!/bin/sh\nexec sleep 3600\n" {
		t.Fatalf("installed app.sh = %q", got)
	}
	if got := r.installed("mode"); got != "ok\n" {
		t.Fatalf("installed mode = %q", got)
	}
	for name, want := range map[string]os.FileMode{"app.sh": 0o755, "mode": 0o755} {
		// the rig writes both files 0755 into the remote; git keeps the executable bit
		if fi, err := os.Stat(filepath.Join(r.Dir, name)); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v %v, want %o", name, fi, err, want)
		}
	}
	old := make([]byte, 64)
	if n, _ := running.Read(old); string(old[:n]) != "#!/bin/sh\necho old\n" {
		t.Fatalf("the old invocation saw %q: the file was rewritten in place", old[:n])
	}
	ents, _ := os.ReadDir(r.Dir)
	if len(ents) != 2 {
		t.Fatalf("install_dir has stray files: %v", ents)
	}
	if r.Builds() != 1 || deploy.CurrentSHA(r.S) != sha {
		t.Fatalf("builds %d, current %s", r.Builds(), deploy.CurrentSHA(r.S))
	}
}

// test:install-way-records-deployed-commit (D-458): a good install is recorded
// like a host deploy (current, deploy.jsonl, the live report that makes the
// requirements live), a merge request deploys the next commit, an unchanged
// commit installs nothing, status shows the version, and restart/stop/start
// are told there is no process instead of failing.
func TestInstallWayRecordsDeployedCommit(t *testing.T) {
	t.Parallel()
	r := newInstallRig(t, "")
	first := r.Commit("ok")
	r.request(deploy.Request{Service: "tool", Manual: true})
	if deploy.CurrentSHA(r.S) != first || len(r.Live) != 1 || r.Live[0] != first {
		t.Fatalf("current %s, live reports %v", deploy.CurrentSHA(r.S), r.Live)
	}
	recs := deploy.Records(r.S)
	if len(recs) != 1 || recs[0].Result != deploy.ResultOK || recs[0].To != first {
		t.Fatalf("records: %+v", recs)
	}
	second := r.Commit("ok2")
	r.request(deploy.Request{Repo: "acme/app", Files: []string{"mode"}}) // a merge: deploy=auto
	if deploy.CurrentSHA(r.S) != second || r.installed("mode") != "ok2\n" || len(r.Live) != 2 {
		t.Fatalf("merge did not install: current %s, mode %q, live %v", deploy.CurrentSHA(r.S), r.installed("mode"), r.Live)
	}
	r.request(deploy.Request{Repo: "acme/app", Files: []string{"mode"}})
	if recs := deploy.Records(r.S); len(recs) != 2 {
		t.Fatalf("the same commit again: %+v", recs)
	}
	if st := deploy.StatusText(r.Home, map[string]*services.Service{"tool": r.S}, ""); !strings.Contains(st, second[:7]) || !strings.Contains(st, "已安装") || strings.Contains(st, "已停止") {
		t.Fatalf("status: %s", st)
	}
	if res := r.Dep.Restart(context.Background(), r.S); res.Result != deploy.ResultSkipped {
		t.Fatalf("restart: %+v", res)
	}
	r.Dep.StopService(context.Background(), r.S)
	r.Dep.StartService(context.Background(), r.S)
	if n := r.Notices(); strings.Count(n, "没有进程") != 3 || len(deploy.Records(r.S)) != 2 {
		t.Fatalf("restart/stop/start notices: %q", n)
	}
	if _, err := os.Stat(filepath.Join(r.S.Dir, "run", "stopped")); err == nil {
		t.Fatal("stop wrote a stop marker for a service that has no process")
	}
}

// test:install-way-failure-keeps-old-files (D-458): a failing build or a
// missing artifact leaves install_dir and current as they were, fails like a
// host deploy that did not switch (recorded, owner told), and a later good
// commit installs.
func TestInstallWayFailureKeepsOldFiles(t *testing.T) {
	t.Parallel()
	r := newInstallRig(t, "grep -q bad mode && exit 1; echo b >> $COUNTER")
	good := r.Commit("ok")
	r.request(deploy.Request{Service: "tool", Manual: true})
	before := r.installed("mode")
	r.Commit("bad")
	res := r.Deploy(r.S)
	if res.Result != deploy.ResultFailed || !res.NotSwitched || !strings.Contains(res.Detail, "构建失败") {
		t.Fatalf("failing build: %+v", res)
	}
	if r.installed("mode") != before || deploy.CurrentSHA(r.S) != good {
		t.Fatalf("a failed build changed the install: mode %q, current %s", r.installed("mode"), deploy.CurrentSHA(r.S))
	}
	if !strings.Contains(r.Notices(), "部署失败（未切换）") {
		t.Fatalf("owner not told: %q", r.Notices())
	}
	// the build passes but an artifact is not there: nothing is replaced either
	r.Put("mode", "ok3\n")
	if err := os.Remove(filepath.Join(r.Remote, "app.sh")); err != nil {
		t.Fatal(err)
	}
	Git(t, r.Remote, "add", "-A")
	Git(t, r.Remote, "commit", "-q", "-m", "drop app.sh")
	res = r.Deploy(r.S)
	if res.Result != deploy.ResultFailed || !strings.Contains(res.Detail, "app.sh") {
		t.Fatalf("missing artifact: %+v", res)
	}
	if r.installed("mode") != before || r.installed("app.sh") == "" || deploy.CurrentSHA(r.S) != good {
		t.Fatalf("a failed install changed the files: mode %q, current %s", r.installed("mode"), deploy.CurrentSHA(r.S))
	}
	if ents, _ := os.ReadDir(r.Dir); len(ents) != 2 {
		t.Fatalf("install_dir has stray files: %v", ents)
	}
}
