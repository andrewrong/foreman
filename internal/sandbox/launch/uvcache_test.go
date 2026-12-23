package launch

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

func mkUv(t *testing.T, root string, extra ...string) {
	t.Helper()
	paths := append([]string{
		"CACHEDIR.TAG", ".gitignore",
		"archive-v0/h1/pkg/mod.py", "archive-v0/h1/pkg-1.dist-info/METADATA", "archive-v0/h2/top.py",
		"sdists-v9/pypi/pkg/1.0/hash/src.tar", "sdists-v9/editable/x/y",
		"wheels-v6/pypi/pkg/1.whl", "simple-v25/pypi/pkg.rkyv", "interpreter-v4/i.json", "builds-v0/b",
	}, extra...)
	for _, p := range paths {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

// TestUvCacheFarmLinksEntriesBelowTheTopLevel: the hash and top-level
// directories of an unpacked wheel are real (uv looks for the .dist-info there
// and copy mode does not follow a linked directory); the files below them are
// links into the warm version (D-178 ⑥).
func TestUvCacheFarmLinksEntriesBelowTheTopLevel(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "uv")
	mkUv(t, src)
	if err := cloneCache(src, dst, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"archive-v0/h1", "archive-v0/h1/pkg", "archive-v0/h1/pkg-1.dist-info"} {
		if fi, err := os.Lstat(filepath.Join(dst, p)); err != nil || !fi.IsDir() {
			t.Errorf("%s must be a real directory (%v)", p, err)
		}
	}
	for _, p := range []string{"archive-v0/h1/pkg/mod.py", "archive-v0/h1/pkg-1.dist-info/METADATA", "archive-v0/h2/top.py"} {
		if tgt, err := os.Readlink(filepath.Join(dst, p)); err != nil || tgt != filepath.Join(src, p) {
			t.Errorf("%s must link to the warm entry: %q, %v", p, tgt, err)
		}
	}
	if exists(filepath.Join(dst, "sdists-v9", "editable", "x")) {
		t.Error("the editable sdists are not private and empty")
	}
	if !exists(filepath.Join(dst, "wheels-v6", "pypi", "pkg", "1.whl")) || !exists(filepath.Join(dst, "CACHEDIR.TAG")) {
		t.Error("the other buckets and root files were not carried over")
	}
}

// TestRunEnvSetsUvLinkModeOnlyForLinkedFarm: through the launcher, a Run whose
// checkout dies with its run dir and whose uv cache links into the warm version
// gets UV_LINK_MODE=symlink (clone and copy mode fail on that layout). A Run whose
// checkout outlives it (a session's) gets the same (D-184: its stale .venv is
// dropped first); a cache of unknown layout is cloned whole; a caller cannot set the name.
func TestRunEnvSetsUvLinkModeOnlyForLinkedFarm(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		extra     []string
		repoInRun bool
		want      string
		farm      bool // the cache is a farm: built sdists linked, editable private and empty
	}{
		{"checkout in the run dir", nil, true, "symlink", true},
		{"checkout outlives the run dir", nil, false, "symlink", true},
		{"unknown bucket", []string{"brand-new-v1/data"}, true, "symlink", true},
	} {
		e := newCacheEnv(t)
		publish(t, e.master, "1")
		v, _ := LiveVersion(e.master)
		mkUv(t, filepath.Join(e.master, v, "uv"), c.extra...)
		repo := e.repo
		if c.repoInRun {
			repo = filepath.Join(e.run, "repo")
			if err := os.MkdirAll(repo, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		pol, err := policy.New(policy.Inputs{SessionRepo: repo, RunTmp: e.run, ProjectCacheDir: e.master, DenyWrite: []string{e.master}, Path: e.path,
			LangCaches: map[string]string{"UV_CACHE_DIR": "uv"}, SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
		if err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		ex, err := Launcher{PassThrough: true}.Run(context.Background(), pol, []string{"sh", "-c", `printf %s "$UV_LINK_MODE"`}, IO{Stdout: &out, Stderr: &out})
		if err != nil || ex.Code != 0 || out.String() != c.want {
			t.Errorf("%s: UV_LINK_MODE %q, want %q (%+v, %v)", c.name, out.String(), c.want, ex, err)
		}
		fi, err := os.Lstat(filepath.Join(pol.LangCache("uv"), "archive-v0", "h1", "pkg", "mod.py"))
		if err != nil || (fi.Mode()&os.ModeSymlink != 0) != (c.want != "") {
			t.Errorf("%s: archive entry %v, %v: linked only when the variable is set", c.name, fi, err)
		}
		leaf, err := os.Lstat(filepath.Join(pol.LangCache("uv"), "sdists-v9", "pypi", "pkg", "1.0", "hash"))
		if err != nil || (leaf.Mode()&os.ModeSymlink != 0) != c.farm {
			t.Errorf("%s: built sdist %v, %v: linked exactly when the cache is a farm", c.name, leaf, err)
		}
		if _, err := os.Lstat(filepath.Join(pol.LangCache("uv"), uvLinkedMarker)); (err == nil) != (c.want != "") {
			t.Errorf("%s: farm marker present = %v, want %v", c.name, err == nil, c.want != "")
		}
		if _, err := (Launcher{PassThrough: true}).Run(context.Background(), pol, []string{"true"}, IO{ExtraEnv: map[string]string{"UV_LINK_MODE": "hardlink"}}); err == nil && c.want != "" {
			t.Errorf("%s: a caller set UV_LINK_MODE over the launcher's", c.name)
		}
	}
}

// An unknown bucket (a newer uv) is cloned on its own (D-581); the archive stays
// linked. Only an entry that is not a regular file makes the farm give up, and the
// cache is then cloned whole: slower, never a failure.
func TestUvCacheUnknownLayoutFallsBackToClone(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "uv")
	mkUv(t, src, "brand-new-v1/data")
	if err := os.Symlink("CACHEDIR.TAG", filepath.Join(src, "odd-link")); err != nil {
		t.Fatal(err)
	}
	if err := cloneCache(src, dst, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"brand-new-v1/data", "archive-v0/h1/pkg/mod.py"} {
		fi, err := os.Lstat(filepath.Join(dst, p))
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s: want a real cloned file, got %v %v", p, fi, err)
		}
	}
}

// TestHealthRunLinksUvArchiveWithNewUvBuckets (D-581): a health check's run dir
// is on the RAM disk and outlives the Run, so a copy of the uv archive there
// (a real copy: a clone cannot cross volumes) costs gigabytes every check. A
// master written by a newer uv holds buckets the farm does not know
// (environments-v2, git-v0) and a root file past the copy limit; that used to
// make the whole cache be cloned. Now the archive stays linked, only the
// unknown bucket is cloned, the master is read-only to the sandbox, and the
// farm survives the prune after the check.
func TestHealthRunLinksUvArchiveWithNewUvBuckets(t *testing.T) {
	t.Parallel()
	e := newCacheEnv(t)
	publish(t, e.master, "1")
	v, _ := LiveVersion(e.master)
	warm := filepath.Join(e.master, v, "uv")
	mkUv(t, warm, "environments-v2/env1/pyvenv.cfg", "git-v0/db/x")
	if err := os.WriteFile(filepath.Join(warm, "big.bin"), make([]byte, 2<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(e.run, "l0")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{SessionRepo: repo, RunTmp: e.run, ProjectCacheDir: e.master, DenyWrite: []string{e.master}, Path: e.path,
		LangCaches: map[string]string{"UV_CACHE_DIR": "uv"}, SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"}})
	if err != nil {
		t.Fatal(err)
	}
	uv := pol.LangCache("uv")
	for round := 0; round < 2; round++ { // a second check reuses the kept directory
		var out bytes.Buffer
		ex, err := Launcher{PassThrough: true}.Run(context.Background(), pol, []string{"sh", "-c", `printf %s "$UV_LINK_MODE"`}, IO{Stdout: &out, Stderr: &out})
		if err != nil || ex.Code != 0 || out.String() != "symlink" {
			t.Fatalf("round %d: UV_LINK_MODE %q (%+v, %v)", round, out.String(), ex, err)
		}
		PruneWarmCopies(pol)
		for _, p := range []string{"archive-v0/h1/pkg/mod.py", "archive-v0/h2/top.py"} {
			fi, err := os.Lstat(filepath.Join(uv, p))
			if err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("round %d: %s must link into the master, not be a copy (%v, %v)", round, p, fi, err)
			}
		}
		if !exists(filepath.Join(uv, uvLinkedMarker)) {
			t.Errorf("round %d: the farm lost its marker (pruned as a copy)", round)
		}
	}
	for _, p := range []string{"environments-v2/env1/pyvenv.cfg", "git-v0/db/x", "big.bin"} {
		fi, err := os.Lstat(filepath.Join(uv, p))
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			t.Errorf("%s: want a private copy, got %v, %v", p, fi, err)
		}
	}
	raw, err := pol.WithWarm(policy.Warm{Dir: filepath.Join(e.master, v)}).SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Filesystem struct{ AllowWrite, AllowRead []string }
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	for _, w := range s.Filesystem.AllowWrite {
		if rel, err := filepath.Rel(e.master, w); err == nil && !strings.HasPrefix(rel, "..") {
			t.Errorf("the sandbox may write %s inside the master cache", w)
		}
	}
	if !slices.ContainsFunc(s.Filesystem.AllowRead, func(r string) bool { return strings.HasSuffix(r, v) }) {
		t.Errorf("the leased master version is not readable: %v", s.Filesystem.AllowRead)
	}
}

// TestUvCacheFarmTreatsBucketsByFamily: a newer uv renames the bucket versions
// (sdists-v11, wheels-v8, ...); each gets the handling of its family, and the
// content-addressed files-vN is linked like the archive (D-581).
func TestUvCacheFarmTreatsBucketsByFamily(t *testing.T) {
	t.Parallel()
	src, dst := filepath.Join(t.TempDir(), "uv"), filepath.Join(t.TempDir(), "farm")
	mkUv(t, src, "files-v0/ab/abcd", "sdists-v11/pypi/pkg/2.0/hash/src.tar", "sdists-v11/editable/x/y",
		"wheels-v8/pypi/pkg/1.whl", "simple-v28/pypi/pkg.rkyv", "interpreter-v6/i.json", "builds-v1/b", "archive-v1/h3/top.py", "environments-v2/e/pyvenv.cfg")
	if err := uvFarm(src, dst, true); err != nil {
		t.Fatal(err)
	}
	isLink := func(p string) bool {
		fi, err := os.Lstat(filepath.Join(dst, p))
		return err == nil && fi.Mode()&os.ModeSymlink != 0
	}
	isCopy := func(p string) bool {
		fi, err := os.Lstat(filepath.Join(dst, p))
		return err == nil && fi.Mode().IsRegular()
	}
	for _, p := range []string{"files-v0/ab/abcd", "archive-v1/h3/top.py", "sdists-v11/pypi/pkg/2.0/hash"} {
		if !isLink(p) {
			t.Errorf("%s must link into the warm version", p)
		}
	}
	if fi, err := os.Lstat(filepath.Join(dst, "files-v0/ab")); err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		t.Errorf("files-v0/ab must be a real directory uv can add entries to: %v %v", fi, err)
	}
	for _, p := range []string{"wheels-v8/pypi/pkg/1.whl", "simple-v28/pypi/pkg.rkyv", "interpreter-v6/i.json", "builds-v1/b", "environments-v2/e/pyvenv.cfg"} {
		if !isCopy(p) {
			t.Errorf("%s must be a private copy", p)
		}
	}
	if fi, err := os.Stat(filepath.Join(dst, "sdists-v11/editable")); err != nil || !fi.IsDir() {
		t.Errorf("sdists-v11/editable must be a private directory: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(dst, "sdists-v11/editable")); len(ents) != 0 {
		t.Errorf("sdists-v11/editable must start empty, has %d entries", len(ents))
	}
	// Not linked (a session checkout): the archive and files are cloned, never linked.
	dst2 := filepath.Join(t.TempDir(), "farm")
	if err := uvFarm(src, dst2, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"files-v0/ab/abcd", "archive-v1/h3/top.py"} {
		if fi, err := os.Lstat(filepath.Join(dst2, p)); err != nil || !fi.Mode().IsRegular() {
			t.Errorf("unlinked farm: %s must be a copy (%v, %v)", p, fi, err)
		}
	}
}
