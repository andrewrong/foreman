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

// test:probe-finds-mise-under-owner-home (D-380): the acceptance program probe
// is `command -v <program>` inside the check sandbox. A `mise` that lives under
// the owner home (a deny root, like ~/.local/bin) with its directory on PATH
// resolves in the real sandbox. Runs only with FOREMAN_TEST_SRT and
// FOREMAN_TEST_NODE_DIR.
func TestProbeFindsMiseUnderOwnerHome(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	d, err := os.MkdirTemp(testkit.ShortRoot(), "fmm")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	root, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(root, "h")
	owner := filepath.Join(root, "owner")
	bin := filepath.Join(owner, ".local", "bin")
	repo := filepath.Join(home, "projects/p/sessions/r1")
	run := filepath.Join(home, "runs/r1")
	mustMkdir(t, filepath.Join(home, "db"), bin, run, repo)
	mustWrite(t, filepath.Join(bin, "mise"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(bin, "mise"), 0o755); err != nil {
		t.Fatal(err)
	}
	pol, err := policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run,
		DenyWrite:  []string{filepath.Join(home, "db")},
		OwnerHome:  owner,
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
		Path:       "/usr/bin:/bin:" + bin, // as the daemon builds it (D-379)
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
	ex, err := launcher.Run(ctx, pol, []string{"sh", "-c", `command -v mise`}, launch.IO{Stdout: &o, Stderr: &e})
	if err != nil {
		t.Fatalf("launch: %v", err)
	}
	if want := filepath.Join(bin, "mise"); ex.Code != 0 || strings.TrimSpace(o.String()) != want {
		t.Errorf("command -v mise: code %d stdout %q stderr %q, want %s", ex.Code, o.String(), trim(e.String()), want)
	}
}
