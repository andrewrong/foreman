package dockerway_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
)

func (r *rig) current() string { return deploy.CurrentSHA(r.svc) }

func (r *rig) lastResult() string {
	rs := r.records()
	if len(rs) == 0 {
		return ""
	}
	return rs[len(rs)-1].Result
}

func hasNoBuild(c dockerway.Cmd) bool { return slices.Contains(c.Args, "--no-build") }

// test:docker-deploy-composes-release (D-345): a manual deploy exports the
// commit to releases/<sha>/, builds and ups the compose project from there with
// the keeper variables (and their CREW_ aliases) in compose's environment, and
// records the deploy.
func TestDockerDeployComposesRelease(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	sha := r.commit()
	r.manual("", false)
	rel := filepath.Join(r.svc.Dir, "releases", sha)
	for _, f := range []string{"compose.yaml", "app/main.txt"} {
		if _, err := os.Stat(filepath.Join(rel, f)); err != nil {
			t.Errorf("release lacks %s: %v", f, err)
		}
	}
	calls := r.dock.composeCalls()
	if len(calls) != 2 || subOf(calls[0]) != "build" || subOf(calls[1]) != "up -d" {
		t.Fatalf("compose calls: %+v", calls)
	}
	want := []string{"compose", "-p", "web", "--project-directory", rel, "-f", filepath.Join(rel, "compose.yaml"), "build"}
	if !slices.Equal(calls[0].Args, want) || calls[0].Dir != rel {
		t.Errorf("build argv = %v dir %s, want %v dir %s", calls[0].Args, calls[0].Dir, want, rel)
	}
	img := "web:" + sha[:7]
	for k, v := range map[string]string{"KEEPER_IMAGE": img, "CREW_IMAGE": img, "KEEPER_SERVICE_DIR": r.svc.Dir, "CREW_SERVICE_DIR": r.svc.Dir,
		"KEEPER_SECRETS": "/secrets", "CREW_SECRETS": "/secrets", "KEEPER_SERVICE": "web", "KEEPER_SHA": sha, "MODE": "prod"} {
		if got := envOf(calls[1], k); got != v {
			t.Errorf("env %s = %q, want %q", k, got, v)
		}
	}
	if r.current() != sha {
		t.Errorf("current = %q, want %q", r.current(), sha)
	}
	if rs := r.records(); len(rs) != 1 || rs[0].Result != deploy.ResultOK || rs[0].To != sha {
		t.Errorf("records: %+v", rs)
	}
	if !strings.Contains(r.notices(), "已上线") {
		t.Errorf("notices: %s", r.notices())
	}
}

// test:docker-current-follows-settle (D-345): current keeps naming the last
// version that settled while the new one is brought up, and moves only after.
func TestDockerCurrentFollowsSettle(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	a := r.commit()
	r.manual("", false)
	b := r.commit()
	var currentAtUp string
	r.dock.compose = func(_ context.Context, sub string, _ dockerway.Cmd) (string, error) {
		if sub == "up" {
			currentAtUp = r.current()
		}
		return "", nil
	}
	r.manual("", false)
	if currentAtUp != a {
		t.Errorf("current during up = %q, want the old version %q", currentAtUp, a)
	}
	if r.current() != b {
		t.Errorf("current after settle = %q, want %q", r.current(), b)
	}
	// A third version never settles: current stays on b.
	c := r.commit()
	r.dock.poll = func(int) []fakeC {
		return []fakeC{{Name: "web-1", State: "exited", WorkDir: filepath.Join(r.svc.Dir, "releases", c)}}
	}
	r.manual("", false)
	if r.current() != b {
		t.Errorf("current after a failed settle = %q, want %q", r.current(), b)
	}
}

// test:docker-conflict-refuses-foreign-containers (D-345): containers of the
// compose project that were not created from this service's releases (crew's
// app/) stop the first deploy before anything is exported or run, until the
// owner takes over explicitly.
func TestDockerConflictRefusesForeignContainers(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	sha := r.commit()
	r.dock.cs = []fakeC{{Name: "web-1", State: "running", WorkDir: "/crew/web/app"}}
	r.manual("", false)
	if n := len(r.dock.composeCalls()); n != 0 {
		t.Fatalf("compose ran %d times despite a foreign container", n)
	}
	if _, err := os.Stat(filepath.Join(r.svc.Dir, "releases", sha)); err == nil {
		t.Error("a refused deploy exported a release")
	}
	if r.current() != "" || r.lastResult() != deploy.ResultFailed {
		t.Errorf("current %q, last result %q", r.current(), r.lastResult())
	}
	if n := r.notices(); !strings.Contains(n, "--takeover") || !strings.Contains(n, "/crew/web/app") {
		t.Errorf("the notice must name the container's directory and the takeover flag: %s", n)
	}
	r.manual("", true) // the owner confirms
	if r.current() != sha || r.lastResult() != deploy.ResultOK {
		t.Errorf("takeover: current %q, last result %q, notices %s", r.current(), r.lastResult(), r.notices())
	}
	// Now the containers come from our own release: no flag needed.
	sha2 := r.commit()
	r.manual("", false)
	if r.current() != sha2 {
		t.Errorf("second deploy: current %q, notices %s", r.current(), r.notices())
	}
	// The check runs on every deploy, not only the first: a foreign container
	// that shows up later refuses the next one.
	r.dock.cs = append(r.dock.cs, fakeC{Name: "web-2", State: "running", WorkDir: "/crew/web/app"})
	before := len(r.dock.composeCalls())
	sha3 := r.commit()
	r.manual("", false)
	if r.current() != sha2 || len(r.dock.composeCalls()) != before || r.lastResult() != deploy.ResultFailed {
		t.Errorf("third deploy %s: current %q, last result %q", sha3[:7], r.current(), r.lastResult())
	}
}

// test:docker-failure-rolls-back-once (D-345): an up or settle failure rolls
// back once to the previous settled version from its own release directory,
// without building, and the owner is told.
func TestDockerFailureRollsBackOnce(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	a := r.commit()
	r.manual("", false)
	b := r.commit()
	r.dock.compose = func(_ context.Context, sub string, c dockerway.Cmd) (string, error) {
		if sub == "up" && envOf(c, "KEEPER_SHA") == b {
			return "port is already allocated", errors.New("exit status 1")
		}
		return "", nil
	}
	r.manual("", false)
	var back []dockerway.Cmd
	for _, c := range r.dock.composeCalls() {
		if hasNoBuild(c) {
			back = append(back, c)
		}
	}
	relA := filepath.Join(r.svc.Dir, "releases", a)
	if len(back) != 1 || back[0].Dir != relA || envOf(back[0], "KEEPER_IMAGE") != "web:"+a[:7] || !slices.Contains(back[0].Args, "up") {
		t.Fatalf("rollback calls: %+v", back)
	}
	if r.current() != a || r.lastResult() != deploy.ResultRolledBack {
		t.Errorf("current %q, last result %q", r.current(), r.lastResult())
	}
	if n := r.notices(); !strings.Contains(n, "已回滚") || !strings.Contains(n, "port is already allocated") {
		t.Errorf("notices: %s", n)
	}

	// A rollback that fails too is not tried again, and the deploy is failed.
	c := r.commit()
	r.dock.compose = func(_ context.Context, sub string, cmd dockerway.Cmd) (string, error) {
		if sub == "up" {
			return "boom", errors.New("exit status 1")
		}
		return "", nil
	}
	before := len(r.dock.composeCalls())
	r.manual(c, false)
	var ups int
	for _, cmd := range r.dock.composeCalls()[before:] {
		if slices.Contains(cmd.Args, "up") {
			ups++
		}
	}
	if ups != 2 || r.lastResult() != deploy.ResultFailed {
		t.Errorf("ups %d (one try, one rollback), last result %q", ups, r.lastResult())
	}

	// The very first deploy has nothing to go back to.
	r2 := newRig(t, nil)
	r2.commit()
	r2.dock.compose = r.dock.compose
	r2.manual("", false)
	if r2.lastResult() != deploy.ResultFailed || !strings.Contains(r2.notices(), "没有可回滚的版本") {
		t.Errorf("first deploy: %q, notices %s", r2.lastResult(), r2.notices())
	}
}

// test:docker-rollback-needs-image (D-345): the rollback runs only when the
// previous version's release directory and its <image>:<7-char sha> image are
// still there; otherwise nothing is touched and the owner is told.
func TestDockerRollbackNeedsImage(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		damage func(r *rig, a string)
		want   string
	}{
		"image gone":   {func(r *rig, a string) { delete(r.dock.images, "web:"+a[:7]) }, "web:"},
		"release gone": {func(r *rig, a string) { _ = os.RemoveAll(filepath.Join(r.svc.Dir, "releases", a)) }, "release 目录"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, nil)
			a := r.commit()
			r.manual("", false)
			if !r.dock.images["web:"+a[:7]] {
				t.Fatal("the fake docker did not keep the built image")
			}
			b := r.commit()
			tc.damage(r, a)
			r.dock.compose = func(_ context.Context, sub string, c dockerway.Cmd) (string, error) {
				if sub == "up" && envOf(c, "KEEPER_SHA") == b {
					return "", errors.New("exit status 1")
				}
				return "", nil
			}
			r.manual("", false)
			for _, c := range r.dock.composeCalls() {
				if hasNoBuild(c) {
					t.Fatalf("rolled back without the old version: %v", c.Args)
				}
			}
			if r.lastResult() != deploy.ResultFailed || r.current() != a {
				t.Errorf("last result %q, current %q", r.lastResult(), r.current())
			}
			if n := r.notices(); !strings.Contains(n, "没有回滚") || !strings.Contains(n, tc.want) {
				t.Errorf("notices: %s", n)
			}
		})
	}
}

// test:docker-timeouts-and-cooldown (D-345): build is cut off after 30 minutes
// and up after 5 on the injected clock, a failed deploy cools the service down
// for an hour for automatic deploys, and a build failure leaves what runs alone.
func TestDockerTimeoutsAndCooldown(t *testing.T) {
	t.Parallel()
	r := newRig(t, nil)
	a := r.commit()
	r.manual("", false)
	r.commit()
	r.dock.compose = func(ctx context.Context, sub string, _ dockerway.Cmd) (string, error) {
		if sub == "build" {
			r.clk.Advance(30 * time.Minute)
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "", nil
	}
	before := len(r.dock.composeCalls())
	r.manual("", false)
	calls := r.dock.composeCalls()[before:]
	if len(calls) != 1 || subOf(calls[0]) != "build" {
		t.Fatalf("after a build timeout only the build ran: %+v", calls)
	}
	if r.current() != a || r.lastResult() != deploy.ResultFailed || !strings.Contains(r.notices(), "超过 30m0s") {
		t.Errorf("current %q, last %q, notices %s", r.current(), r.lastResult(), r.notices())
	}

	// up hangs: cut off after 5 minutes, then the rollback runs.
	r.dock.compose = func(ctx context.Context, sub string, c dockerway.Cmd) (string, error) {
		if sub == "up" && !hasNoBuild(c) {
			r.clk.Advance(5 * time.Minute)
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "", nil
	}
	r.manual("", false)
	if r.lastResult() != deploy.ResultRolledBack || !strings.Contains(r.notices(), "超过 5m0s") {
		t.Errorf("up timeout: last %q, notices %s", r.lastResult(), r.notices())
	}

	// Cooldown: an automatic deploy right after is not tried; after the hour it is.
	r.dock.compose = nil
	n := len(r.dock.composeCalls())
	r.request(deploy.Request{ID: "m1", Repo: "acme/web", Files: []string{"app/main.txt"}})
	if len(r.dock.composeCalls()) != n {
		t.Fatal("an automatic deploy ran during the cooldown")
	}
	r.clk.Advance(deploy.Cooldown + time.Minute)
	r.request(deploy.Request{ID: "m2", Repo: "acme/web", Files: []string{"app/main.txt"}})
	if len(r.dock.composeCalls()) == n || r.lastResult() != deploy.ResultOK {
		t.Errorf("after the cooldown: calls %d->%d, last %q", n, len(r.dock.composeCalls()), r.lastResult())
	}
}

func upCall(r *rig) dockerway.Cmd {
	var up dockerway.Cmd
	for _, c := range r.dock.composeCalls() {
		if strings.HasPrefix(subOf(c), "up -d") {
			up = c
		}
	}
	return up
}

// test:docker-takeover-recreates-from-release (D-615): a takeover deploy whose
// image and compose are unchanged still moves the containers into the release
// directory (compose up --force-recreate), and the deploy only counts as ok
// once the running container's working-dir label is that release. A
// recreate that leaves the container in the old directory fails the deploy; an
// ordinary redeploy never passes --force-recreate.
func TestDockerTakeoverRecreatesFromRelease(t *testing.T) {
	t.Parallel()
	t.Run("recreates", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, nil)
		sha := r.commit()
		r.dock.stickyUp = true
		r.dock.cs = []fakeC{{Name: "web-1", State: "running", WorkDir: "/crew/web/app"}}
		r.manual("", true)
		if up := upCall(r); !slices.Contains(up.Args, "--force-recreate") {
			t.Errorf("takeover up argv lacks --force-recreate: %v", up.Args)
		}
		rel := filepath.Join(r.svc.Dir, "releases", sha)
		if r.current() != sha || r.lastResult() != deploy.ResultOK || r.dock.cs[0].WorkDir != rel {
			t.Errorf("current %q result %q workdir %q notices %s", r.current(), r.lastResult(), r.dock.cs[0].WorkDir, r.notices())
		}
		sha2 := r.commit()
		r.manual("", false)
		if up := upCall(r); slices.Contains(up.Args, "--force-recreate") || r.current() != sha2 {
			t.Errorf("ordinary redeploy: argv %v current %q", up.Args, r.current())
		}
	})
	t.Run("label mismatch fails", func(t *testing.T) {
		t.Parallel()
		r := newRig(t, nil)
		r.commit()
		r.dock.stickyUp, r.dock.ignoreRecreate = true, true
		r.dock.cs = []fakeC{{Name: "web-1", State: "running", WorkDir: "/crew/web/app"}}
		r.manual("", true)
		if r.current() != "" || r.lastResult() != deploy.ResultFailed {
			t.Errorf("current %q result %q", r.current(), r.lastResult())
		}
		if n := r.notices(); !strings.Contains(n, "/crew/web/app") {
			t.Errorf("notice must name the stale working dir: %s", n)
		}
	})
}
