package probe

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// TestSandboxCcFindsSdkHeaders (D-366): with the Command Line Tools first on
// PATH (as the daemon builds it), cc compiles a file that includes stdio.h
// inside srt, as a cargo build script (bundled sqlite3 and the like) does with
// `cc --target=arm64-apple-macosx`. Before the fix the bare clang driver found
// no sysroot: "'stdio.h' file not found". Runs only on macOS with the Command
// Line Tools, FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR.
func TestSandboxCcFindsSdkHeaders(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	const cltBin = "/Library/Developer/CommandLineTools/usr/bin"
	if _, err := os.Stat(filepath.Join(cltBin, "cc")); err != nil {
		t.Skip("no Command Line Tools cc")
	}
	d, err := os.MkdirTemp(testkit.ShortRoot(), "fmt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	root, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "h")
	repo := filepath.Join(home, "projects/p/sessions/r1")
	run := filepath.Join(home, "runs/r1")
	mustMkdir(t, filepath.Join(home, "db"), filepath.Join(root, "owner"), run, repo)
	mustWrite(t, filepath.Join(repo, "a.c"), "#include <stdio.h>\nint main(void) { return puts(\"hi\") < 0; }\n")
	pol, err := policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run,
		DenyWrite:  []string{filepath.Join(home, "db")},
		OwnerHome:  filepath.Join(root, "owner"),
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
		Path:       cltBin + ":/usr/bin:/bin",
	})
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
	defer cancel()
	var o, e bytes.Buffer
	script := `cd "` + repo + `" && cc --target=arm64-apple-macosx -c a.c -o "$TMPDIR/a.o" && cc -o "$TMPDIR/a.out" "$TMPDIR/a.o" && "$TMPDIR/a.out"`
	ex, err := launcher.Run(ctx, pol, []string{"/bin/sh", "-c", script}, launch.IO{Stdout: &o, Stderr: &e})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if ex.Code != 0 || strings.TrimSpace(o.String()) != "hi" {
		t.Errorf("cc inside srt: code %d stdout %q stderr %q", ex.Code, o.String(), trim(e.String()))
	}
}
