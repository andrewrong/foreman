package check

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/testkit"
)

// fetchProfiles is the typescript profile of the web root with a fetch command
// that fills the fake store (and counts its runs), and a prepare that reports
// what the run's own copy of the store holds: what the check's prepare sees.
func fetchProfiles(w *world, fetch []string) []model.Profile {
	p := tsOnlyEslint([]string{"sh", "-c", `echo "prepare-saw $(cat "$FAKE_STORE/pkg" 2>/dev/null)"`})[0]
	p.Warm = [][]string{{"true"}}
	p.Caches = map[string]string{"FAKE_STORE": "cache/p/fake-store"}
	p.Fetch = [][]string{fetch}
	return []model.Profile{p}
}

// warmVersionName is the name of the (only) warm version directory of master.
func warmVersionName(master string) string {
	es, _ := os.ReadDir(master)
	for _, e := range es {
		if strings.HasPrefix(e.Name(), "v-") {
			return e.Name()
		}
	}
	return ""
}

func (w *world) fetchCount() int {
	b, _ := os.ReadFile(filepath.Join(w.root, "fetch-count"))
	return strings.Count(string(b), "\n")
}

func (w *world) okFetch() []string {
	return []string{"sh", "-c", `echo ran >> "` + filepath.Join(w.root, "fetch-count") + `"; echo from-fetch > "$FAKE_STORE/pkg"; echo "scripts=$pnpm_config_ignore_scripts hooks=$pnpm_config_ignore_pnpmfile"`}
}

// requirementWorld is a world whose cache master has a live warm version that
// recorded an older tool signature for the web root, and whose checkout
// declares pnpm.
func requirementWorld(t *testing.T) *world {
	t.Helper()
	w := newWorldSeeded(t, nil, skippedRootSeed())
	master, version := warmNoGoProject(t, w)
	testkit.WriteFileMode(t, filepath.Join(master, version, "tool-sig"), `{"typescript web":"old-tools"}`, 0o600)
	w.env.Policy.ProjectCacheDir, w.env.Policy.CacheRoot = master, ""
	w.env.Policy.LangCaches = map[string]string{"FAKE_STORE": "fake-store"}
	return w
}

func runRequirement(t *testing.T, w *world, profs []model.Profile) (model.Event, string) {
	t.Helper()
	// Each run changes a file, so each is a new commit; the count lives in the world's root.
	counter := filepath.Join(w.root, "req-runs")
	b, _ := os.ReadFile(counter)
	n := len(b) + 1
	testkit.WriteFile(t, counter, strings.Repeat("x", n))
	w.writeFiles(map[string]string{"web/src/a.ts": "export const a = 'requirement-" + strconv.Itoa(n) + "'\n"})
	r := w.req()
	r.Commands, r.Profiles, r.Override = nil, profs, wideOverride([]string{"sh", "-c", "true"})
	ev, err := Run(context.Background(), w.env, r)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := os.ReadFile(filepath.Join(r.RunDir, L0LogFile)) // an infra event may stop before the log
	return ev, string(log)
}

// test:check-fetches-requirement-dependencies-once (D-549): a requirement whose
// tool files differ from the warm version's downloads its dependencies before
// prepare, into its own cache; the prepare then sees them in its run copy; a
// second check of the same lockfile downloads nothing, and the warm version is
// untouched.
func TestCheckFetchesRequirementDependenciesOnce(t *testing.T) {
	t.Parallel()
	w := requirementWorld(t)
	ev, log := runRequirement(t, w, fetchProfiles(w, w.okFetch()))
	if ev.Name != model.EventCheckPass {
		t.Fatalf("event %+v\n%s", ev, log)
	}
	mustHave(t, log, "scripts=true hooks=true", "prepare-saw from-fetch")
	if strings.Index(log, "scripts=true") > strings.Index(log, "prepare-saw") {
		t.Errorf("the download must precede prepare:\n%s", log)
	}
	if n := w.fetchCount(); n != 1 {
		t.Fatalf("%d downloads, want 1", n)
	}
	if ev, log = runRequirement(t, w, fetchProfiles(w, w.okFetch())); ev.Name != model.EventCheckPass || w.fetchCount() != 1 {
		t.Fatalf("second check: event %+v, %d downloads\n%s", ev, w.fetchCount(), log)
	}
	mustHave(t, log, "prepare-saw from-fetch")
	req := filepath.Join(w.env.Policy.ProjectCacheDir, "req")
	if es, _ := os.ReadDir(req); len(es) != 1 {
		t.Errorf("requirement caches %v, want one", es)
	}
	version := filepath.Join(w.env.Policy.ProjectCacheDir, warmVersionName(w.env.Policy.ProjectCacheDir))
	if _, err := os.Stat(filepath.Join(version, "fake-store", "pkg")); err == nil {
		t.Error("the download reached the warm version")
	}
}

// A check whose tool files match the warm version's downloads nothing.
func TestCheckSkipsFetchWhenToolsUnchanged(t *testing.T) {
	t.Parallel()
	w := requirementWorld(t)
	master := w.env.Policy.ProjectCacheDir
	version := warmVersionName(master)
	testkit.WriteFileMode(t, filepath.Join(master, version, "tool-sig"), `{}`, 0o600) // no record for the root
	ev, log := runRequirement(t, w, fetchProfiles(w, w.okFetch()))
	if ev.Name != model.EventCheckPass || w.fetchCount() != 0 {
		t.Fatalf("event %+v, %d downloads\n%s", ev, w.fetchCount(), log)
	}
}

// test:check-fetch-lockfile-failure-goes-to-coder (D-549 with D-544): a download
// that fails on a lockfile mismatch is the coder's check_fail.
func TestCheckFetchLockfileFailureGoesToCoder(t *testing.T) {
	t.Parallel()
	w := requirementWorld(t)
	ev, log := runRequirement(t, w, fetchProfiles(w, lockfilePrepare(t)))
	if ev.Name != model.EventCheckFail || len(ev.FailingTests) != 1 || ev.FailingTests[0] != "lockfile" {
		t.Fatalf("event %+v, want check_fail with failing test lockfile\n%s", ev, log)
	}
}

// test:check-fetch-failure-is-infra-and-not-retried (D-549): another download
// failure is an infra event naming the download and carrying its output, and
// the same lockfile does not run it again.
func TestCheckFetchFailureIsInfraAndNotRetried(t *testing.T) {
	t.Parallel()
	w := requirementWorld(t)
	bad := []string{"sh", "-c", `echo ran >> "` + filepath.Join(w.root, "fetch-count") + `"; echo 'ERR_PNPM_FETCH_404 no such package'; exit 3`}
	ev, _ := runRequirement(t, w, fetchProfiles(w, bad))
	if ev.Name != model.EventInfra {
		t.Fatalf("event %+v", ev)
	}
	mustHave(t, ev.Detail+ev.LogTail, "download of the requirement's own dependencies failed", "ERR_PNPM_FETCH_404")
	if ev, _ = runRequirement(t, w, fetchProfiles(w, bad)); ev.Name != model.EventInfra || w.fetchCount() != 1 {
		t.Fatalf("second check: event %+v, %d runs, want infra and 1 run", ev, w.fetchCount())
	}
}

// test:lang-warms-fetch-only-for-pnpm (D-549 ⑤): only a pnpm root gets the fetch
// command; npm, yarn and bun roots have none (their fetch can run dependency code).
func TestLangWarmsFetchOnlyForPnpm(t *testing.T) {
	t.Parallel()
	for pm, want := range map[string]bool{"pnpm@12.0.0": true, "npm@10.0.0": false, "yarn@4.0.0": false, "bun@1.2.0": false} {
		src := t.TempDir()
		testkit.WriteFile(t, filepath.Join(src, "package.json"), `{"packageManager": "`+pm+`"}`)
		testkit.WriteFile(t, filepath.Join(src, "a.ts"), "x\n")
		p := tsOnlyEslint([]string{"true"})[0]
		p.Warm, p.Fetch = [][]string{{"true"}}, [][]string{{"pnpm", "fetch"}}
		got := LangWarms([]model.Profile{p}, src)
		if len(got) != 1 || (len(got[0].Fetch) > 0) != want {
			t.Errorf("%s: fetch %v, want present=%v", pm, got, want)
		}
	}
}
