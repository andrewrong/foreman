package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A requirement window's private TMPDIR (the writes of its builds, test
// checkouts and node_modules installs) goes under runtime.toml tmp_root, the
// one setting that names the RAM disk; the sandbox may write there, the session
// is told the root (FOREMAN_TMP_ROOT, for the project's own short test dirs),
// and the development window gets the root too but keeps its own TMPDIR. A root
// that is not a directory (the RAM disk is unmounted) falls back to /tmp.
// test:window-tmp-root (D-514)
func TestWindowTmpRoot(t *testing.T) {
	r := newRig(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r.tmpRoot = root
	r.ok("add", "p0-one")
	r.ok("_exec", "p0-one")

	tmp := r.envVar("TMPDIR")
	if filepath.Dir(tmp) != root || !strings.HasPrefix(filepath.Base(tmp), "fw-") {
		t.Errorf("TMPDIR = %q, want an fw-* directory directly under tmp_root %s", tmp, root)
	}
	if st, err := os.Stat(tmp); err != nil || !st.IsDir() {
		t.Errorf("TMPDIR %s is not there, and the sandbox cannot create it: %v", tmp, err)
	}
	if got := r.envVar("FOREMAN_TMP_ROOT"); got != root {
		t.Errorf("FOREMAN_TMP_ROOT = %q, want %q", got, root)
	}
	if got := r.settings().Env["FOREMAN_TMP_ROOT"]; got != root {
		t.Errorf("FOREMAN_TMP_ROOT does not reach the session settings: %q", got)
	}
	profile := r.read(r.prefixed("--append-profile="))
	if !strings.Contains(profile, `(subpath "`+root+`")`) {
		t.Errorf("profile does not let the session write under tmp_root:\n%s", profile)
	}
	if !strings.Contains(profile, `(allow file-read* (subpath "`+root+`"))`) {
		t.Errorf("profile does not let the session read tmp_root:\n%s", profile)
	}

	r.ok("add", "main")
	r.ok("_exec", "main")
	if got := r.envVar("FOREMAN_TMP_ROOT"); got != root {
		t.Errorf("main window: FOREMAN_TMP_ROOT = %q, want %q", got, root)
	}
	if r.settings().Env["TMPDIR"] != "" {
		t.Errorf("main window got a private TMPDIR")
	}

	r.tmpRoot = filepath.Join(root, "unmounted")
	r.ok("add", "p0-two")
	r.ok("_exec", "p0-two")
	if got := r.envVar("TMPDIR"); !strings.HasPrefix(got, filepath.Join(tmpDir(), "fw-")) {
		t.Errorf("missing tmp_root: TMPDIR = %q, want a fw-* directory under %s", got, tmpDir())
	}
	if got := r.envVar("FOREMAN_TMP_ROOT"); got != "" {
		t.Errorf("missing tmp_root: FOREMAN_TMP_ROOT = %q, want none", got)
	}
}
