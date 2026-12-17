package launch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

func envValue(env []string, name string) string {
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, name+"="); ok {
			return v
		}
	}
	return ""
}

// test:tmp-root-moves-run-temp-dirs (D-499): with the temp root set, a Run's
// short TMPDIR (fm-*) and the language warm-up directory (fw-*) are created
// under it, not under /tmp, and the child environment of the warm-up points
// TMPDIR and GOTMPDIR at that directory; the sandbox may write there.
func TestTmpRootMovesRunTempDirs(t *testing.T) {
	root := testkit.TinyDir(t)
	t.Setenv(TmpRootEnv, root)

	dir, err := EnsureShortTmp("r1", "/h1/runs/r1")
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != root {
		t.Errorf("short TMPDIR %s not directly under the configured root %s", dir, root)
	}

	master, src, sb, path := fillEnv(t, "#!/bin/sh\n")
	stage := filepath.Join(master, "v-live")
	if err := os.MkdirAll(stage, 0o700); err != nil {
		t.Fatal(err)
	}
	w := Warm{Master: master, Src: src, Path: path, Sandbox: sb, Langs: []LangWarm{{Lang: "go", Dir: "."}}}
	pol, cleanup, err := langPolicy(w, stage)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	tmp := envValue(pol.Env(), "TMPDIR")
	if filepath.Dir(tmp) != root || !strings.HasPrefix(filepath.Base(tmp), "fw-") {
		t.Errorf("language warm-up dir %s is not an fw-* directory under %s", tmp, root)
	}
	if got := envValue(pol.Env(), "GOTMPDIR"); got != tmp {
		t.Errorf("GOTMPDIR = %q, want the run's temp dir %q", got, tmp)
	}
	b, err := pol.SettingsJSON()
	if err != nil {
		t.Fatal(err)
	}
	var s struct{ Filesystem struct{ AllowWrite []string } }
	if err := json.Unmarshal(b, &s); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range s.Filesystem.AllowWrite {
		found = found || p == tmp
	}
	if !found {
		t.Errorf("allowWrite %v lacks the run temp dir %s", s.Filesystem.AllowWrite, tmp)
	}
}

// A configured root that cannot be used is an error, never a silent fall back
// to /tmp (that would put the writes back on the disk the owner moved them from).
// test:tmp-root-unusable-is-an-error (D-499): a configured root that does not
// exist is an error, not a silent fallback to /tmp.
func TestTmpRootUnusableIsAnError(t *testing.T) {
	t.Setenv(TmpRootEnv, filepath.Join(testkit.TinyDir(t), "missing"))
	if dir, err := EnsureShortTmp("r1", "/h1/runs/r1"); err == nil {
		t.Errorf("EnsureShortTmp under a missing root = %s, want an error", dir)
	}
}
