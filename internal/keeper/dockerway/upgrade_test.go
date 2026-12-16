package dockerway_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/keeper/configedit"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
	"github.com/andrewrong/foreman/internal/keeper/supervise"
	"github.com/andrewrong/foreman/internal/notify/ask"
)

// upOwner is the owner's channel: it keeps the asks and answers the test sets.
type upOwner struct {
	mu      sync.Mutex
	asks    []ask.Ask
	answers map[string]string
}

func (o *upOwner) Ask(_ context.Context, a ask.Ask) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.asks = append(o.asks, a)
	return nil
}

func (o *upOwner) Answer(_ context.Context, id string) (string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.answers[id], nil
}

func (o *upOwner) answer(a ask.Ask, option string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.answers[a.ID] = option
}

func (o *upOwner) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.asks)
}

// upgrades wires the upgrade notices into the rig's keeper the way
// cmd/foreman does (D-476) and returns the owner they ask.
func (r *rig) upgrades() *upOwner {
	r.t.Helper()
	o := &upOwner{answers: map[string]string{}}
	r.keeper.DockerWatch = r.newUpgrades(o).Poll
	return o
}

func (r *rig) newUpgrades(o *upOwner) *configedit.Upgrades {
	return &configedit.Upgrades{Clock: r.clk, Owner: o, Images: r.way,
		Notify:  r.dep.Notify,
		Restart: func(ctx context.Context, s *services.Service) { r.dep.Restart(ctx, s) }}
}

func (r *rig) poll() {
	r.t.Helper()
	if err := r.keeper.Poll(context.Background()); err != nil {
		r.t.Fatal(err)
	}
}

// installProgram atomically puts a program with body at path, with a
// modification time of the given hour.
func installProgram(t *testing.T, path, body string, hour int) {
	t.Helper()
	when := time.Date(2026, time.December, 10, hour, 0, 0, 0, time.Local)
	if err := os.WriteFile(path+".new", []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path+".new", when, when); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".new", path); err != nil {
		t.Fatal(err)
	}
}

// externalRig is a rig whose keeper also keeps the external service "ollama",
// started from a program the test can replace on disk.
func externalRig(t *testing.T) (r *rig, o *upOwner, prog string, pid func() int) {
	t.Helper()
	r = newRig(t, nil)
	prog = filepath.Join(t.TempDir(), "ollama")
	installProgram(t, prog, "#!/bin/sh\nexec sleep 3600\n", 9)
	ext := &services.Service{Name: "ollama", Way: "external", Dir: filepath.Join(r.home, "services", "ollama"), Boot: true, Run: []string{prog}}
	if err := ext.Finish(r.home); err != nil {
		t.Fatal(err)
	}
	r.keeper.Services = func() (map[string]*services.Service, error) {
		return map[string]*services.Service{"web": r.svc, "ollama": ext}, nil
	}
	t.Cleanup(func() { r.dep.Sup.Stop("ollama", 0) })
	o = r.upgrades()
	r.poll() // keeper starts ollama
	pid = func() int { p, _ := r.dep.Sup.Running("ollama"); return p }
	if pid() == 0 {
		t.Fatal("setup: ollama was not started")
	}
	r.poll()
	if o.count() != 0 {
		t.Fatalf("setup: an unchanged program was offered: %+v", o.asks)
	}
	return r, o, prog, pid
}

// test:upgrade-external-notice-once (D-476): when the program on disk differs
// from the one the running external service started from, the owner gets one
// approvable ask naming the service and what a yes does; polling again, or a
// keeper that restarted in between, asks nothing more for that same program.
func TestUpgradeExternalNoticeOnce(t *testing.T) {
	r, o, prog, _ := externalRig(t)
	installProgram(t, prog, "#!/bin/sh\n# v2\nexec sleep 3600\n", 10)
	r.poll()
	if o.count() != 1 {
		t.Fatalf("asks after the program changed: %d", o.count())
	}
	a := o.asks[0]
	text := a.Title + a.Situation + a.What + a.Changes
	for _, want := range []string{"ollama", "重启", "升级"} {
		if !strings.Contains(text, want) {
			t.Fatalf("ask lacks %q:\n%s", want, text)
		}
	}
	if len(a.Options) != 2 || a.Options[0].ID != "apply" || a.Options[1].ID != "reject" {
		t.Fatalf("options: %+v", a.Options)
	}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}
	r.poll()
	r.keeper.DockerWatch = r.newUpgrades(o).Poll // the keeper restarted
	r.poll()
	if o.count() != 1 {
		t.Fatalf("the same program was offered again: %d asks", o.count())
	}
}

// test:upgrade-external-approve-restarts (D-476): the owner's yes restarts that
// one service, which then runs the new program; the record is refreshed so the
// change is no longer pending, and nothing is asked again.
func TestUpgradeExternalApproveRestarts(t *testing.T) {
	r, o, prog, pid := externalRig(t)
	old := pid()
	installProgram(t, prog, "#!/bin/sh\n# v2\nexec sleep 3600\n", 10)
	r.poll()
	if got := supervise.ProgramText(filepath.Join(r.home, "services", "ollama")); !strings.Contains(got, "重启后生效") {
		t.Fatalf("setup: status does not show the pending update: %q", got)
	}
	if pid() != old {
		t.Fatal("the service restarted before the owner answered")
	}
	o.answer(o.asks[0], "apply")
	r.poll()
	if pid() == 0 || pid() == old {
		t.Fatalf("pid %d after the approval (was %d): the service was not restarted", pid(), old)
	}
	if got := supervise.ProgramText(filepath.Join(r.home, "services", "ollama")); strings.Contains(got, "重启后生效") {
		t.Fatalf("the update still waits for a restart: %q", got)
	}
	r.poll()
	if o.count() != 1 {
		t.Fatalf("asked again after the upgrade: %d", o.count())
	}
}

// test:upgrade-external-reject-keeps-running (D-476): a no leaves the service
// running on the old process and the same program is never offered again; a
// later, different program is.
func TestUpgradeExternalRejectKeepsRunning(t *testing.T) {
	r, o, prog, pid := externalRig(t)
	old := pid()
	installProgram(t, prog, "#!/bin/sh\n# v2\nexec sleep 3600\n", 10)
	r.poll()
	o.answer(o.asks[0], "reject")
	r.poll()
	r.poll()
	if pid() != old || o.count() != 1 {
		t.Fatalf("pid %d (was %d), %d asks after a rejection", pid(), old, o.count())
	}
	installProgram(t, prog, "#!/bin/sh\n# v3\nexec sleep 3600\n", 11)
	r.poll()
	if o.count() != 2 || o.asks[1].ID == o.asks[0].ID {
		t.Fatalf("a newer program was not offered: %+v", o.asks)
	}
}

// imageDocker stands in for the registry side of docker over the rig's fake:
// what compose declares, what is pulled locally and at the registry.
type imageDocker struct {
	*fakeDocker
	compose  string              // compose config --format json output
	local    map[string][]string // ref -> RepoDigests of the local image
	ids      map[string]string   // ref -> image id
	registry map[string]string   // ref -> digest at the registry; missing: unreachable
	newID    map[string]string   // ref -> image id a pull brings
	newDig   map[string]string   // ref -> repo digest a pull brings
	pulls    []string            // refs pulled, in order
	tags     [][2]string         // docker tag <id> <ref>, in order
	lookups  int                 // registry digest lookups
	pullErr  error               // pulls fail
	upFails  int                 // the next n compose ups of existing images fail
}

func (d *imageDocker) Run(ctx context.Context, c dockerway.Cmd) (string, error) {
	if handled, out, err := d.handle(c.Args); handled {
		return out, err
	}
	return d.fakeDocker.Run(ctx, c)
}

// handle answers the image and registry commands; handled is false for the rest.
func (d *imageDocker) handle(a []string) (handled bool, out string, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	fail := fmt.Errorf("exit status 1")
	switch {
	case a[0] == "compose" && a[len(a)-3] == "config":
		return true, "time=2026-12-16T01:02:03Z level=warning msg=\"variable is not set\"\n" + d.compose, nil
	case a[0] == "image" && len(a) == 5 && strings.Contains(a[3], "RepoDigests"):
		ds, found := d.local[a[4]]
		if !found {
			return true, "Error: No such image", fail
		}
		return true, "[\"" + strings.Join(ds, "\",\"") + "\"]\n", nil
	case a[0] == "image" && len(a) == 5 && a[3] == "{{.Id}}":
		return true, d.ids[a[4]] + "\n", nil
	case a[0] == "buildx":
		d.lookups++
		dig, found := d.registry[a[3]]
		if !found {
			return true, "ERROR: failed to authorize", fail
		}
		return true, dig + "\n", nil
	case a[0] == "pull":
		d.pulls = append(d.pulls, a[1])
		if d.pullErr != nil {
			return true, "pull access denied", d.pullErr
		}
		d.ids[a[1]], d.local[a[1]] = d.newID[a[1]], []string{d.newDig[a[1]]}
		return true, "", nil
	case a[0] == "tag":
		d.tags = append(d.tags, [2]string{a[1], a[2]})
		d.ids[a[2]] = a[1]
		return true, "", nil
	case a[0] == "compose" && a[len(a)-1] == "--no-build" && d.upFails > 0:
		d.upFails--
		return true, "container web-db-1 failed to start", fail
	}
	return false, "", nil
}

const (
	oldDigest = "sha256:aaaa0000"
	newDigest = "sha256:bbbb1111"
)

// imageRig is a deployed docker service whose compose file builds "web" and
// pulls postgres:16, with the upgrade notices wired in.
func imageRig(t *testing.T) (*rig, *upOwner, *imageDocker) {
	t.Helper()
	r := newRig(t, nil)
	r.manual(r.commit(), false)
	d := &imageDocker{fakeDocker: r.dock,
		compose:  `{"name":"web","services":{"web":{"build":{"context":"."},"image":"web:abc1234"},"db":{"image":"postgres:16"}}}`,
		local:    map[string][]string{"postgres:16": {"postgres@" + oldDigest}, "web:abc1234": nil},
		ids:      map[string]string{"postgres:16": "sha256:id-old"},
		registry: map[string]string{"postgres:16": oldDigest},
		newID:    map[string]string{"postgres:16": "sha256:id-new"},
		newDig:   map[string]string{"postgres:16": "postgres@" + newDigest}}
	r.way.Runner = d
	return r, r.upgrades(), d
}

func (d *imageDocker) setRegistry(ref, digest string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.registry[ref] = digest
}

// unreachable makes the registry stop answering for ref and resets the local
// copy to digest.
func (d *imageDocker) unreachable(ref, digest string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.registry, ref)
	d.local[ref] = []string{digest}
}

func (d *imageDocker) lookupCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.lookups
}

// test:upgrade-docker-detects-new-image-daily (D-476): a pulled (not built)
// compose image whose tag now has another digest at the registry than the
// local image is offered to the owner once; the registry is asked at most once
// a day, an unreachable registry offers nothing, and the built image is never
// looked up.
func TestUpgradeDockerDetectsNewImageDaily(t *testing.T) {
	r, o, d := imageRig(t)
	r.poll()
	if o.count() != 0 || d.lookupCount() != 1 {
		t.Fatalf("up to date: %d asks, %d lookups", o.count(), d.lookupCount())
	}
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	r.clk.Advance(23 * time.Hour)
	r.poll()
	if o.count() != 0 || d.lookupCount() != 1 {
		t.Fatalf("checked again within a day: %d asks, %d lookups", o.count(), d.lookupCount())
	}
	r.clk.Advance(2 * time.Hour)
	r.poll()
	if o.count() != 1 || d.lookupCount() != 2 {
		t.Fatalf("after a day: %d asks, %d lookups", o.count(), d.lookupCount())
	}
	text := o.asks[0].Title + o.asks[0].Situation + o.asks[0].What + o.asks[0].Changes
	for _, want := range []string{"web", "postgres:16", newDigest, "回滚"} {
		if !strings.Contains(text, want) {
			t.Fatalf("ask lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "web:abc1234") || len(d.pulls) != 0 {
		t.Fatalf("the built image was offered or something was pulled before the yes: %v", d.pulls)
	}
	r.clk.Advance(25 * time.Hour)
	r.poll()
	if o.count() != 1 {
		t.Fatalf("the same new image was offered again: %d", o.count())
	}
	d.unreachable("postgres:16", "postgres@"+oldDigest)
	r.clk.Advance(25 * time.Hour)
	r.poll() // must not fail the poll or offer anything
	if o.count() != 1 {
		t.Fatalf("an unreachable registry produced an ask: %d", o.count())
	}
}

// test:upgrade-docker-approve-pulls-and-recreates (D-476): the owner's yes
// pulls the new image and recreates only that compose project; the owner is
// told, and the image is not offered again.
func TestUpgradeDockerApprovePullsAndRecreates(t *testing.T) {
	r, o, d := imageRig(t)
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	o.answer(o.asks[0], "apply")
	before := len(r.dock.composeCalls())
	r.poll()
	if strings.Join(d.pulls, ",") != "postgres:16" {
		t.Fatalf("pulls: %v", d.pulls)
	}
	calls := r.dock.composeCalls()
	last := calls[len(calls)-1]
	if len(calls) == before || !strings.HasSuffix(subOf(last), "up -d --no-build") || !strings.Contains(strings.Join(last.Args, " "), "-p web") {
		t.Fatalf("no recreate of the web project after the pull: %v", calls[before:])
	}
	if !strings.Contains(r.notices(), "已升级") || !strings.Contains(r.notices(), "postgres:16") {
		t.Fatalf("owner not told:\n%s", r.notices())
	}
	r.clk.Advance(25 * time.Hour)
	r.poll()
	if o.count() != 1 {
		t.Fatalf("offered again after the upgrade: %d", o.count())
	}
}

// test:upgrade-docker-failure-rolls-back (D-476): when the recreate on the new
// image does not come up, the previous image is tagged back and the project
// recreated again, and the owner is told it went back; when that fails too the
// owner is told to check at once.
func TestUpgradeDockerFailureRollsBack(t *testing.T) {
	r, o, d := imageRig(t)
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	o.answer(o.asks[0], "apply")
	d.upFails = 1
	r.poll()
	if len(d.tags) != 1 || d.tags[0] != [2]string{"sha256:id-old", "postgres:16"} {
		t.Fatalf("the old image was not tagged back: %v", d.tags)
	}
	n := r.notices()
	if !strings.Contains(n, "升级失败") || !strings.Contains(n, "已回滚") || !strings.Contains(n, "postgres:16") {
		t.Fatalf("owner not told of the rollback:\n%s", n)
	}
	if d.ids["postgres:16"] != "sha256:id-old" {
		t.Fatalf("local tag is %q", d.ids["postgres:16"])
	}

	r, o, d = imageRig(t)
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	o.answer(o.asks[0], "apply")
	d.upFails = 2
	r.poll()
	if n := r.notices(); !strings.Contains(n, "回滚") || !strings.Contains(n, "立即检查") {
		t.Fatalf("owner not told the rollback failed:\n%s", n)
	}

	r, o, d = imageRig(t)
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	o.answer(o.asks[0], "apply")
	d.pullErr = fmt.Errorf("exit status 1")
	callsBefore := len(r.dock.composeCalls())
	r.poll()
	if len(r.dock.composeCalls()) != callsBefore || !strings.Contains(r.notices(), "升级失败") {
		t.Fatalf("a failed pull touched the project or went unreported:\n%s", r.notices())
	}
}

// test:upgrade-docker-reject-keeps-image (D-476): a no pulls nothing, recreates
// nothing and does not ask again for the same image.
func TestUpgradeDockerRejectKeepsImage(t *testing.T) {
	r, o, d := imageRig(t)
	d.setRegistry("postgres:16", newDigest)
	r.poll()
	o.answer(o.asks[0], "reject")
	callsBefore := len(r.dock.composeCalls())
	r.poll()
	r.clk.Advance(25 * time.Hour)
	r.poll()
	if len(d.pulls) != 0 || len(r.dock.composeCalls()) != callsBefore || o.count() != 1 {
		t.Fatalf("pulls %v, compose %d->%d, asks %d", d.pulls, callsBefore, len(r.dock.composeCalls()), o.count())
	}
}
