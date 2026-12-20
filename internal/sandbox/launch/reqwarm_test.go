package launch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// reqFixture is a master warmed by a fake package manager (tool version "v1"),
// plus a requirement checkout that can change its tool files and lockfile. The
// fake tool logs every call with the download-safety variables it saw.
type reqFixture struct {
	master, src, count string
	sb                 *LangSandbox
	path               string
	dir                string // language root; "" is the repository root
}

func newReqFixture(t *testing.T) *reqFixture { return newReqFixtureAt(t, "") }

func newReqFixtureAt(t *testing.T, dir string) *reqFixture {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "frq")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	count := filepath.Join(root, "calls.log")
	tool := "#!/bin/sh\necho \"$1 scripts=$pnpm_config_ignore_scripts/$npm_config_ignore_scripts hooks=$pnpm_config_ignore_pnpmfile/$npm_config_ignore_pnpmfile vstore=${pnpm_config_virtual_store_dir:+set}/${npm_config_virtual_store_dir:+set}\" >> " + count + "\n" +
		"if [ \"$1\" = bad ]; then echo 'ERR_PNPM_NO_MATCHING_VERSION boom'; exit 3; fi\n" +
		"echo x > \"$FAKE_STORE/pkg\"\n"
	master, src, sb, path := fillEnv(t, tool)
	f := &reqFixture{master: master, src: src, count: count, sb: sb, path: path, dir: dir}
	writeFiles(t, src, map[string]string{"mise.toml": "[tools]\nnode = \"24\"\n", "package.json": "{}\n", "pnpm-lock.yaml": "lock1\n"})
	if dir != "" {
		if err := os.MkdirAll(filepath.Join(src, dir), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFiles(t, src, map[string]string{dir + "/package.json": "{}\n"})
	}
	if res, err := WarmCache(context.Background(), f.warm("warm")); err != nil || !res.Warmed {
		t.Fatalf("warm = %+v, %v", res, err)
	}
	f.clearCalls(t)
	return f
}

func (f *reqFixture) warm(cmd string) Warm {
	return Warm{Master: f.master, Src: f.src, Commit: "c1", Path: f.path, Sandbox: f.sb, Langs: []LangWarm{f.lang(cmd)}}
}

func (f *reqFixture) lang(fetch string) LangWarm {
	d := f.dir
	if d == "" {
		d = "."
	}
	return LangWarm{Lang: "typescript", Dir: d, Caches: map[string]string{"FAKE_STORE": "fake-store"},
		Commands: [][]string{{"fakepm", "warm"}}, Fetch: [][]string{{"fakepm", fetch}}}
}

func (f *reqFixture) req(key, fetch string) ReqWarm {
	return ReqWarm{Master: f.master, Key: key, Src: f.src, Langs: []LangWarm{f.lang(fetch)}, Sandbox: f.sb}
}

func (f *reqFixture) lines(t *testing.T) []string {
	t.Helper()
	b, _ := os.ReadFile(f.count)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (f *reqFixture) clearCalls(t *testing.T) {
	t.Helper()
	_ = os.Remove(f.count)
}

func (f *reqFixture) upgradeTool(t *testing.T) {
	t.Helper()
	writeFiles(t, f.src, map[string]string{"mise.toml": "[tools]\nnode = \"26\"\n"})
}

func (f *reqFixture) nFetch(t *testing.T) int {
	t.Helper()
	n := 0
	for _, l := range f.lines(t) {
		if strings.HasPrefix(l, "fetch ") || strings.HasPrefix(l, "bad ") {
			n++
		}
	}
	return n
}

// D-549 ①: a warm-up records the tool signature of each root it warmed.
func TestWarmRecordsToolSignature(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	live, _ := LiveVersion(f.master)
	sigs := loadToolSigs(filepath.Join(f.master, live))
	if sigs["typescript ."] == "" {
		t.Fatalf("no tool signature recorded: %v", sigs)
	}
}

// D-549 ①: the download runs only when the requirement's tool files differ
// from what the live warm version recorded.
func TestRequirementFetchAfterToolChange(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || res.Fetched || res.Dir != "" || f.nFetch(t) != 0 {
		t.Fatalf("unchanged tools: %+v, %v, calls %v", res, err, f.lines(t))
	}
	f.upgradeTool(t)
	res, err = WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || !res.Fetched || res.Dir != ReqCacheDir(f.master, "task/a") || f.nFetch(t) != 1 {
		t.Fatalf("changed tools: %+v, %v, calls %v", res, err, f.lines(t))
	}
	if b, err := os.ReadFile(filepath.Join(res.Dir, "fake-store", "pkg")); err != nil || strings.TrimSpace(string(b)) != "x" {
		t.Errorf("the requirement cache holds no download: %q, %v", b, err)
	}
}

// D-549 ①: a live version warmed before the record existed never triggers one.
func TestRequirementFetchNeedsToolRecord(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	live, _ := LiveVersion(f.master)
	if err := os.Remove(filepath.Join(f.master, live, toolSigName)); err != nil {
		t.Fatal(err)
	}
	f.upgradeTool(t)
	res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil || res.Fetched || f.nFetch(t) != 0 {
		t.Fatalf("no record: %+v, %v, calls %v", res, err, f.lines(t))
	}
}

// D-549 ②: only the requirement's own directory is written.
func TestRequirementFetchWritesOnlyItsOwnCache(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	before := files(t, f.master)
	f.upgradeTool(t)
	if _, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil {
		t.Fatal(err)
	}
	prefix := filepath.Join(reqDirName, "task_a") + string(filepath.Separator)
	for p := range files(t, f.master) {
		if !before[p] && !strings.HasPrefix(p, prefix) {
			t.Errorf("the download wrote %s outside the requirement's cache", p)
		}
	}
}

// D-549 ③: once per requirement and lockfile content; a new lockfile fetches again.
func TestRequirementFetchOncePerLockfile(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	f.upgradeTool(t)
	for i := 0; i < 2; i++ {
		res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
		if err != nil || res.Dir == "" {
			t.Fatalf("call %d: %+v, %v", i, res, err)
		}
	}
	if n := f.nFetch(t); n != 1 {
		t.Fatalf("%d downloads for one lockfile, want 1", n)
	}
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock2\n"})
	if _, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil {
		t.Fatal(err)
	}
	if n := f.nFetch(t); n != 2 {
		t.Errorf("%d downloads after the lockfile changed, want 2", n)
	}
}

// D-549 ③: a failed download is a clear error, recorded, and not run again for
// the same lockfile; a changed lockfile gets a new try.
func TestRequirementFetchFailureIsRecordedNotRetried(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	f.upgradeTool(t)
	_, err := WarmRequirement(context.Background(), f.req("task/a", "bad"))
	if !errors.Is(err, ErrReqWarm) || !strings.Contains(err.Error(), "ERR_PNPM_NO_MATCHING_VERSION boom") {
		t.Fatalf("error %v", err)
	}
	if _, err2 := WarmRequirement(context.Background(), f.req("task/a", "bad")); !errors.Is(err2, ErrReqWarm) || !strings.Contains(err2.Error(), "boom") {
		t.Fatalf("second error %v", err2)
	}
	if n := f.nFetch(t); n != 1 {
		t.Fatalf("%d runs of the failing download, want 1", n)
	}
	writeFiles(t, f.src, map[string]string{"pnpm-lock.yaml": "lock2\n"})
	_, _ = WarmRequirement(context.Background(), f.req("task/a", "bad"))
	if n := f.nFetch(t); n != 2 {
		t.Errorf("%d runs after the lockfile changed, want 2", n)
	}
}

// D-549 ④: the download command gets the settings that turn lifecycle scripts
// and .pnpmfile hooks off, and only the profile's fetch command runs.
func TestRequirementFetchBlocksPackageScripts(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	f.upgradeTool(t)
	if _, err := WarmRequirement(context.Background(), f.req("task/a", "fetch")); err != nil {
		t.Fatal(err)
	}
	got := f.lines(t)
	if len(got) != 1 || got[0] != "fetch scripts=true/true hooks=true/true vstore=set/set" {
		t.Fatalf("download calls %q", got)
	}
}

// D-549 ⑤: a check's prepare clones the requirement's own download in place of
// the warm version's.
func TestPrepareCachesCloneFromRequirementCache(t *testing.T) {
	t.Parallel()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "frp")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeAllWritable(root) })
	repo, run, req := filepath.Join(root, "repo"), filepath.Join(root, "run"), filepath.Join(root, "req")
	for _, d := range []string{repo, run, filepath.Join(root, "deny"), filepath.Join(req, "fake-store")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(req, "fake-store", "pkg"), []byte("from-req"), 0o600); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{SessionRepo: repo, RunTmp: run, DenyWrite: []string{filepath.Join(root, "deny")}, Path: "/usr/bin:/bin",
		LangCaches: map[string]string{"FAKE_STORE": "fake-store"},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	pol = pol.WithReqCache(req)
	prepareCaches(pol, nil, false)
	if b, err := os.ReadFile(filepath.Join(pol.LangCache("fake-store"), "pkg")); err != nil || string(b) != "from-req" {
		t.Fatalf("run cache holds %q, %v", b, err)
	}
}

// D-549 ④: only the newest few requirement caches stay.
func TestRequirementCachePruned(t *testing.T) {
	t.Parallel()
	f := newReqFixture(t)
	f.upgradeTool(t)
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < reqKeep+3; i++ {
		d := filepath.Join(f.master, reqDirName, "old"+string(rune('a'+i)))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(d, base.Add(time.Duration(i)*time.Hour), base.Add(time.Duration(i)*time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	res, err := WarmRequirement(context.Background(), f.req("task/a", "fetch"))
	if err != nil {
		t.Fatal(err)
	}
	es, _ := os.ReadDir(filepath.Join(f.master, reqDirName))
	if len(es) != reqKeep {
		t.Errorf("%d requirement caches kept, want %d", len(es), reqKeep)
	}
	if !isDir(res.Dir) {
		t.Error("the active requirement's cache was pruned")
	}
	if isDir(filepath.Join(f.master, reqDirName, "olda")) || !isDir(filepath.Join(f.master, reqDirName, "oldi")) {
		t.Error("prune must drop the oldest and keep the newest")
	}
}
