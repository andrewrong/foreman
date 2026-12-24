package launch

import (
	"bytes"
	"crypto/sha256"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// cacheEntry writes the Go disk cache entry for action seed into dir through the
// helper's own writer, and returns the action id.
func cacheEntry(t *testing.T, dir, seed string) []byte {
	t.Helper()
	aid := sha256.Sum256([]byte("action " + seed))
	body := []byte("output of " + seed)
	oid := sha256.Sum256(body)
	if _, err := putEntry(dir, aid[:], oid[:], body); err != nil {
		t.Fatal(err)
	}
	return aid[:]
}

// answers is what the GOCACHEPROG helper says to a get of aid.
func answers(overlay, base string, aid []byte) bool {
	return !handleProg(progRequest{Command: "get", ActionID: aid}, nil, overlay, base).Miss
}

// pruneEnv is a cache env plus the policy of its Run dir (policy resolves
// symlinks, so the run paths are taken from it, as the Launcher does).
func pruneEnv(t *testing.T) (*cacheEnv, policy.Policy) {
	t.Helper()
	e := newCacheEnv(t)
	pol, err := policy.New(policy.Inputs{SessionRepo: e.repo, RunTmp: e.run, ProjectCacheDir: e.master, Path: e.path,
		DenyWrite: []string{e.master}, LangCaches: map[string]string{"UV_CACHE_DIR": "uv"},
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	return e, pol
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// A health check's run directory keeps its caches between checks. What the warm
// version already has (a private copy made before D-178, an entry the warm-up
// caught up with) is removed after the check; what only the directory has stays,
// so the next check hits the cache exactly as it would have.
func TestPruneWarmCopiesKeepsWhatWarmLacks(t *testing.T) {
	t.Parallel()
	e, pol := pruneEnv(t)
	publish(t, e.master, "1")
	lease, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	base := filepath.Join(lease.Dir, goCacheName)
	overlay := pol.GoCache()
	var dup, only [][]byte
	for _, s := range []string{"a", "b", "c"} {
		dup = append(dup, cacheEntry(t, base, s))
		cacheEntry(t, overlay, s) // the same action in the private copy
	}
	for _, s := range []string{"x", "y"} {
		only = append(only, cacheEntry(t, overlay, s))
	}
	uvWarm := filepath.Join(lease.Dir, "uv")
	mkUv(t, uvWarm)
	uvRun := pol.LangCache("uv")
	mkUv(t, uvRun) // a full copy: no link marker

	if n := PruneWarmCopies(pol); n != 0 {
		t.Fatalf("pruned %d without a record of the warm version the directory was made from", n)
	}
	writeMarker(e.master, filepath.Dir(overlay), lease.Name)
	before := countFiles(t, overlay)
	if n := PruneWarmCopies(pol); n == 0 {
		t.Fatal("nothing pruned")
	}
	for _, aid := range append(dup, only...) {
		if !answers(overlay, base, aid) {
			t.Errorf("action %x is no longer answered by overlay or base", aid[:4])
		}
	}
	for _, aid := range dup {
		if _, _, _, _, ok := lookupEntry(overlay, aid); ok {
			t.Errorf("action %x is still copied in the directory", aid[:4])
		}
	}
	for _, aid := range only {
		if _, _, _, _, ok := lookupEntry(overlay, aid); !ok {
			t.Errorf("action %x, which the warm cache lacks, was removed", aid[:4])
		}
	}
	if got := countFiles(t, overlay); got != 2*len(only) || got >= before {
		t.Errorf("overlay has %d files after, %d before; want only the %d files of the entries warm lacks", got, before, 2*len(only))
	}
	if exists(uvRun) {
		t.Error("the full copy of the uv cache was kept")
	}
	if !exists(filepath.Join(uvWarm, "archive-v0")) || !exists(filepath.Join(base, "e-1")) {
		t.Error("the warm version was touched")
	}
}

// Entries the warm version lacks stay. A directory whose warm version is gone
// is the only copy: it stays whole.
func TestPruneWarmCopiesLeavesFarmsAndOrphans(t *testing.T) {
	t.Parallel()
	e, pol := pruneEnv(t)
	run := pol.RunTmp()
	publish(t, e.master, "1")
	lease, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	mkUv(t, filepath.Join(lease.Dir, "uv"))
	cacheEntry(t, pol.GoCache(), "only-here")
	writeMarker(e.master, run, lease.Name)
	before := countFiles(t, run)
	PruneWarmCopies(pol)
	if got := countFiles(t, run); got != before {
		t.Errorf("a farm and entries unknown to warm: %d files before, %d after", before, got)
	}
	lease.Close()
	publish(t, e.master, "2") // version 1 is no longer live nor leased: removed
	if exists(filepath.Join(e.master, lease.Name)) {
		t.Fatal("version 1 still exists")
	}
	if n := PruneWarmCopies(pol); n != 0 || countFiles(t, run) != before {
		t.Errorf("pruned %d with the warm version gone", n)
	}
}

// RunTrackingShortTmp removes the short TMPDIRs a test binary made, and only
// those.
func TestRunTrackingShortTmpRemovesWhatTestsCreated(t *testing.T) {
	home := t.TempDir()
	pre, err := EnsureShortTmp("tk0", filepath.Join(home, "runs", "tk0")) // made outside any tracking
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(pre) })
	var made string
	code := RunTrackingShortTmp(func() int {
		made, err = EnsureShortTmp("tk1", filepath.Join(home, "runs", "tk1"))
		if err != nil {
			t.Error(err)
			return 1
		}
		if _, err := EnsureShortTmp("tk0", filepath.Join(home, "runs", "tk0")); err != nil {
			t.Error(err)
		}
		return 7
	})
	if code != 7 {
		t.Errorf("exit code %d, want the wrapped run's 7", code)
	}
	if exists(made) {
		t.Errorf("%s was left behind", made)
	}
	if !exists(pre) {
		t.Error("a directory that existed before the tracked run was removed")
	}
}

// The overlay of a kept Run directory has a bound: past it the directory is
// emptied (what it held was only what the warm version lacks), and at or below
// it nothing is touched.
func TestCapOverlayEmptiesOnlyPastTheBound(t *testing.T) {
	t.Parallel()
	overlay := filepath.Join(t.TempDir(), "gocache")
	for _, seed := range []string{"a", "b", "c"} {
		cacheEntry(t, overlay, seed)
	}
	files := countFiles(t, overlay) // an action entry and an output file each
	if n := capOverlay(overlay, files); n != 0 || countFiles(t, overlay) != files {
		t.Fatalf("at the bound: removed %d, %d files left of %d", n, countFiles(t, overlay), files)
	}
	if n := capOverlay(overlay, files-1); n != files || countFiles(t, overlay) != 0 || !isRealDir(overlay) {
		t.Fatalf("past the bound: removed %d of %d, %d left", n, files, countFiles(t, overlay))
	}
}

// TestPruneWarmCopiesLogsWhatItDid (D-581): the caller drops the count, so the
// daemon log is the only trace of a prune: one line, the reason when it skipped
// and what it removed (entries, directories, bytes) when it did not.
func TestPruneWarmCopiesLogsWhatItDid(t *testing.T) {
	e, pol := pruneEnv(t) // not parallel: the default logger is swapped
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(old) })

	PruneWarmCopies(pol)
	if got := buf.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "warm copies not pruned") || !strings.Contains(got, "no record of the warm version") {
		t.Errorf("a skip must log one line naming the reason, got %q", got)
	}

	publish(t, e.master, "1")
	lease, err := LeaseWarm(e.master)
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	mkUv(t, filepath.Join(lease.Dir, "uv"))
	mkUv(t, pol.LangCache("uv")) // a full copy
	writeMarker(e.master, filepath.Dir(pol.GoCache()), lease.Name)
	buf.Reset()
	PruneWarmCopies(pol)
	got := buf.String()
	if strings.Count(got, "\n") != 1 || !strings.Contains(got, "warm copies pruned") || !strings.Contains(got, "lang_dirs=1") || !strings.Contains(got, "bytes=") || strings.Contains(got, "bytes=0 ") {
		t.Errorf("a prune must log one line with the directories and bytes removed, got %q", got)
	}
}

// mkUv writes the layout of a uv cache (what isUvCache looks at) under root.
func mkUv(t *testing.T, root string) {
	t.Helper()
	for _, p := range []string{"CACHEDIR.TAG", "archive-v0/h1/pkg/mod.py", "wheels-v6/pypi/pkg/1.whl", "simple-v25/pypi/pkg.rkyv"} {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
