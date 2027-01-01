package dockerway_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/keeper/dockerway"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

const week = 7 * 24 * time.Hour

type pImg struct {
	ID      string
	Created time.Time
	Size    int64
	Tags    []string
}

type pCtr struct{ ID, State, Image string }

// pruneDocker is a docker CLI that holds images and containers and refuses,
// loudly, every command the prune is not allowed to run: anything but listing
// and inspecting, and removing one image reference without force.
type pruneDocker struct {
	mu     sync.Mutex
	imgs   []pImg
	ctrs   []pCtr
	failPS bool
	failRm map[string]bool
	t      *testing.T
	calls  [][]string
	rm     []string // image rm targets, in order

	layers map[string][]string // RootFS layers; an image not named has its own one
	arch   map[string]string   // Architecture; "arm64" when not named
	failLS bool                // the dangling listing fails
}

func (f *pruneDocker) Run(_ context.Context, c dockerway.Cmd) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c.Args)
	a := c.Args
	switch {
	case slices.Equal(a, []string{"image", "ls", "-q", "--no-trunc"}):
		return f.imageIDs(false), nil // Docker 29 leaves untagged images out
	case slices.Equal(a, []string{"image", "ls", "-q", "--no-trunc", "--filter", "dangling=true"}):
		if f.failLS {
			return "Cannot connect to the Docker daemon", errors.New("exit 1")
		}
		return f.imageIDs(true), nil
	case len(a) > 4 && slices.Equal(a[:3], []string{"image", "inspect", "--format"}):
		return f.imageInfo(a[4:]), nil
	case slices.Equal(a, []string{"ps", "-a", "-q", "--no-trunc"}):
		if f.failPS {
			return "Cannot connect to the Docker daemon", errors.New("exit 1")
		}
		var ids []string
		for _, c := range f.ctrs {
			ids = append(ids, c.ID)
		}
		return strings.Join(ids, "\n") + "\n", nil
	case len(a) > 4 && slices.Equal(a[:3], []string{"container", "inspect", "--format"}):
		return f.containerInfo(a[4:]), nil
	case len(a) == 3 && a[0] == "image" && a[1] == "rm" && !strings.HasPrefix(a[2], "-"):
		if f.failRm[a[2]] {
			return "Error response from daemon: conflict", errors.New("exit 1")
		}
		f.rm = append(f.rm, a[2])
		return "Untagged: " + a[2] + "\n", nil
	}
	f.t.Errorf("docker command the prune must never run: %v", a)
	return "", errors.New("refused")
}

func (f *pruneDocker) imageIDs(untagged bool) string {
	var ids []string
	for _, i := range f.imgs {
		if (len(i.Tags) == 0) == untagged {
			ids = append(ids, i.ID)
		}
	}
	return strings.Join(ids, "\n") + "\n"
}

func (f *pruneDocker) imageInfo(ids []string) string {
	var out []string
	for _, id := range ids {
		for _, i := range f.imgs {
			if i.ID != id {
				continue
			}
			tags := "null"
			if len(i.Tags) > 0 {
				tags = `["` + strings.Join(i.Tags, `","`) + `"]`
			}
			layers, ok := f.layers[i.ID]
			if !ok {
				layers = []string{"own-" + i.ID}
			}
			arch, ok := f.arch[i.ID]
			if !ok {
				arch = "arm64"
			}
			raw, _ := json.Marshal(layers)
			out = append(out, fmt.Sprintf("%s|%s|%d|%s|%s|%s", i.ID, i.Created.Format(time.RFC3339Nano), i.Size, tags, arch, raw))
		}
	}
	return strings.Join(out, "\n") + "\n"
}

func (f *pruneDocker) containerInfo(ids []string) string {
	var out []string
	for _, id := range ids {
		for _, c := range f.ctrs {
			if c.ID == id {
				out = append(out, c.Image)
			}
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// removed is what image rm was asked to remove, sorted.
func (f *pruneDocker) removed() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.rm)
	slices.Sort(out)
	return out
}

type pruneRig struct {
	home  string
	dock  *pruneDocker
	clk   *clock.Fake
	p     *dockerway.Pruner
	svcs  []*services.Service
	notes []string
	logs  []string
}

func at(day int) time.Time { return time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC) }

// release makes a service whose current link points at sha and whose
// run/prev_good is prev ("" for none).
func release(t *testing.T, name, image, sha, prev string) *services.Service {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for _, d := range []string{filepath.Join(dir, "releases", sha), filepath.Join(dir, "run")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if sha != "" {
		if err := os.Symlink(filepath.Join("releases", sha), filepath.Join(dir, "current")); err != nil {
			t.Fatal(err)
		}
	}
	if prev != "" {
		if err := os.WriteFile(filepath.Join(dir, "run", "prev_good"), []byte(prev+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &services.Service{Name: name, Way: "docker", Image: image, Dir: dir}
}

// newPruneRig is a docker holding:
//
//	web (current c0ffee1, previous b0b0b0b): both kept; 1111111 old and unused;
//	  2222222 old, in a running container; 3333333 old, in a stopped container
//	api (never deployed): its image is not a managed version, kept
//	other/app:v1 tagged, unused, not a project image: kept
//	two untagged images: one unused, one in a running container
func newPruneRig(t *testing.T) *pruneRig {
	t.Helper()
	r := &pruneRig{home: t.TempDir(), clk: clock.NewFake(at(1))}
	r.svcs = []*services.Service{
		release(t, "web", "web", "c0ffee1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "b0b0b0bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"),
		release(t, "api", "api", "", ""),
	}
	r.dock = &pruneDocker{t: t, failRm: map[string]bool{}, imgs: []pImg{
		{"sha256:cur", at(10), 5 << 20, []string{"web:c0ffee1"}},
		{"sha256:prev", at(9), 5 << 20, []string{"web:b0b0b0b"}},
		{"sha256:old1", at(5), 5 << 20, []string{"web:1111111"}},
		{"sha256:oldrun", at(4), 5 << 20, []string{"web:2222222"}},
		{"sha256:oldstop", at(3), 5 << 20, []string{"web:3333333"}},
		{"sha256:api", at(2), 7 << 20, []string{"api:aaaaaaa"}},
		{"sha256:other", at(2), 9 << 20, []string{"other/app:v1"}},
		{"sha256:dangle", at(2), 3 << 20, nil},
		{"sha256:dangrun", at(2), 3 << 20, nil},
	}, ctrs: []pCtr{
		{"c1", "running", "sha256:oldrun"},
		{"c2", "exited", "sha256:oldstop"},
		{"c3", "running", "sha256:dangrun"},
	}}
	r.p = &dockerway.Pruner{Runner: r.dock, Clock: r.clk, Home: r.home,
		Config: dockerway.PruneConfig{Interval: week},
		Notify: func(s string) { r.notes = append(r.notes, s) },
		Logf:   func(f string, a ...any) { r.logs = append(r.logs, fmt.Sprintf(f, a...)) }}
	return r
}

// D-602: a first (default) run only lists what it would delete: nothing is
// removed, the list is in the log, the report file and the owner notice.
// test:docker-prune-dry-run-lists-without-deleting
func TestDockerPruneDryRunListsWithoutDeleting(t *testing.T) {
	r := newPruneRig(t)
	r.p.Poll(context.Background(), r.svcs)
	if got := r.dock.removed(); len(got) != 0 {
		t.Fatalf("dry run removed %v", got)
	}
	rep, ok := dockerway.ReadPruneReport(r.home)
	if !ok || rep.Applied || !rep.At.Equal(at(1)) {
		t.Fatalf("report %+v ok=%v, want a dry run at the fake time", rep, ok)
	}
	var ids []string
	for _, c := range rep.Candidates {
		ids = append(ids, c.ID)
	}
	slices.Sort(ids)
	if want := []string{"sha256:dangle", "sha256:old1"}; !slices.Equal(ids, want) {
		t.Fatalf("report candidates %v, want %v", ids, want)
	}
	if len(r.notes) != 1 || !strings.Contains(r.notes[0], "试运行") || !strings.Contains(r.notes[0], "web:1111111") ||
		!strings.Contains(r.notes[0], "[docker_prune]") || strings.Contains(r.notes[0], "web:c0ffee1") {
		t.Errorf("owner notice: %q", r.notes)
	}
	if !strings.Contains(strings.Join(r.logs, "\n"), "would delete image sha256:old1") {
		t.Errorf("log lacks the would-delete line: %q", r.logs)
	}
}

// D-602: with apply on, exactly the old unused versions of a project and the
// unused untagged images go, by one non-forced image rm each; the current and
// previous version, an image any container (running or stopped) has, a tagged
// image of nobody's project and a never-deployed project's image stay.
// test:docker-prune-apply-keeps-current-previous-and-used
func TestDockerPruneApplyKeepsCurrentPreviousAndUsed(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.p.Poll(context.Background(), r.svcs)
	if got, want := r.dock.removed(), []string{"sha256:dangle", "web:1111111"}; !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v", got, want)
	}
	if len(r.notes) != 1 || strings.Contains(r.notes[0], "试运行") || !strings.Contains(r.notes[0], "web:1111111") {
		t.Errorf("owner notice: %q", r.notes)
	}
}

// D-602: every deletion is logged with image id, tags, size and project.
// test:docker-prune-logs-every-deletion
func TestDockerPruneLogsEveryDeletion(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.p.Poll(context.Background(), r.svcs)
	log := strings.Join(r.logs, "\n")
	for _, want := range []string{"deleted image sha256:old1 tags=[web:1111111] size=5242880 project=web",
		"deleted image sha256:dangle tags=[] size=3145728 project="} {
		if !strings.Contains(log, want) {
			t.Errorf("log lacks %q:\n%s", want, log)
		}
	}
}

// D-602: the prune only lists, inspects and removes one image reference
// without force: it never stops, restarts, kills or removes a container, and
// never touches the Docker VM. (pruneDocker fails the test on anything else.)
// test:docker-prune-never-touches-containers
func TestDockerPruneNeverTouchesContainers(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.p.Poll(context.Background(), r.svcs)
	for _, c := range r.dock.calls {
		switch c[0] {
		case "image", "ps", "container":
		default:
			t.Errorf("unexpected docker call %v", c)
		}
		if slices.Contains(c, "-f") || slices.Contains(c, "--force") {
			t.Errorf("forced call %v", c)
		}
	}
}

// D-602: where "the previous version" is not recorded (no prev_good), the newest
// other image of the project is kept as it, and the older ones go.
// test:docker-prune-previous-falls-back-to-newest
func TestDockerPrunePreviousFallsBackToNewest(t *testing.T) {
	r := newPruneRig(t)
	r.svcs = []*services.Service{release(t, "web", "web", "c0ffee1aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "")}
	r.p.Config.Apply = true
	r.p.Poll(context.Background(), r.svcs)
	// sha256:prev is the newest other web image; 1111111 goes, the rest are used.
	if got, want := r.dock.removed(), []string{"sha256:dangle", "web:1111111"}; !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v", got, want)
	}
}

// D-725: an untagged image that a tagged or used image is built on, that shares
// all its layers with one (a platform child), or that is no runnable image (an
// attestation) stays, and the log says so; docker is never asked to remove it.
// test:docker-prune-keeps-untagged-parents-and-children
func TestDockerPruneKeepsUntaggedParentsAndChildren(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	for _, id := range []string{"sha256:parent", "sha256:child", "sha256:usedparent", "sha256:oldparent", "sha256:attest", "sha256:nolayers", "sha256:sibling"} {
		r.dock.imgs = append(r.dock.imgs, pImg{id, at(2), 3 << 20, nil})
	}
	r.dock.layers = map[string][]string{
		"sha256:cur": {"base", "app", "cur"}, "sha256:parent": {"base", "app"},
		"sha256:other": {"x", "y"}, "sha256:child": {"x", "y"},
		"sha256:dangrun": {"u", "v"}, "sha256:usedparent": {"u"},
		"sha256:old1": {"o", "p"}, "sha256:oldparent": {"o"}, // parent of a version removed in this run
		"sha256:nolayers": {}, "sha256:sibling": {"base", "app", "sibling"},
	}
	r.dock.arch = map[string]string{"sha256:attest": "unknown"}
	r.p.Poll(context.Background(), r.svcs)
	if got, want := r.dock.removed(), []string{"sha256:dangle", "sha256:sibling", "web:1111111"}; !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v", got, want)
	}
	log := strings.Join(r.logs, "\n")
	for _, id := range []string{"sha256:parent", "sha256:child", "sha256:usedparent", "sha256:oldparent", "sha256:attest", "sha256:nolayers"} {
		if !strings.Contains(log, "kept untagged image "+id+" ") {
			t.Errorf("log does not say %s was kept:\n%s", id, log)
		}
	}
}

// D-725: when the untagged images cannot be listed, nothing is deleted.
// test:docker-prune-untagged-listing-failure-keeps-everything
func TestDockerPruneUntaggedListingFailureKeepsEverything(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.dock.failLS = true
	r.p.Poll(context.Background(), r.svcs)
	if got := r.dock.removed(); len(got) != 0 {
		t.Fatalf("removed %v although untagged images are unknown", got)
	}
}

// D-602: when docker cannot say which containers exist, nothing is deleted
// (if unsure, keep): the failure is logged only.
// test:docker-prune-unsure-keeps-everything
func TestDockerPruneUnsureKeepsEverything(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.dock.failPS = true
	r.p.Poll(context.Background(), r.svcs)
	if got := r.dock.removed(); len(got) != 0 {
		t.Fatalf("removed %v although containers are unknown", got)
	}
	if !strings.Contains(strings.Join(r.logs, "\n"), "docker prune") || len(r.notes) != 0 {
		t.Errorf("logs %q notes %q", r.logs, r.notes)
	}
}

// D-602: a failed removal is logged and the others still go; nothing panics.
// test:docker-prune-removal-failure-only-logs
func TestDockerPruneRemovalFailureOnlyLogs(t *testing.T) {
	r := newPruneRig(t)
	r.p.Config.Apply = true
	r.dock.failRm["web:1111111"] = true
	r.p.Poll(context.Background(), r.svcs)
	if got, want := r.dock.removed(), []string{"sha256:dangle"}; !slices.Equal(got, want) {
		t.Fatalf("removed %v, want %v", got, want)
	}
	if !strings.Contains(strings.Join(r.logs, "\n"), "failed to delete image sha256:old1") {
		t.Errorf("logs %q", r.logs)
	}
}

// D-602: weekly cadence by the keeper's clock, kept across restarts in the
// report file; the interval is the configured one.
// test:docker-prune-runs-once-per-interval
func TestDockerPruneRunsOncePerInterval(t *testing.T) {
	r := newPruneRig(t)
	ctx := context.Background()
	r.p.Poll(ctx, r.svcs)
	n := len(r.dock.calls)
	r.clk.Advance(week - time.Minute)
	r.p.Poll(ctx, r.svcs)
	if len(r.dock.calls) != n {
		t.Fatalf("ran again before the interval")
	}
	again := &dockerway.Pruner{Runner: r.dock, Clock: r.clk, Home: r.home, Config: r.p.Config, Notify: r.p.Notify, Logf: r.p.Logf}
	again.Poll(ctx, r.svcs) // a restarted keeper
	if len(r.dock.calls) != n {
		t.Fatalf("a restarted keeper ran again before the interval")
	}
	r.clk.Advance(time.Minute)
	r.p.Poll(ctx, r.svcs)
	if len(r.dock.calls) == n {
		t.Fatalf("did not run after the interval")
	}
	r.p.Config.Interval = 24 * time.Hour
	n = len(r.dock.calls)
	r.clk.Advance(24 * time.Hour)
	r.p.Poll(ctx, r.svcs)
	if len(r.dock.calls) == n {
		t.Fatalf("did not honour the shorter configured interval")
	}
}
