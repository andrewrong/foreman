package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// hostNode returns an installed node version of the host's mise, or skips.
func hostNode(t *testing.T) string {
	t.Helper()
	out, err := exec.Command("mise", "ls", "--installed", "--json", "node").Output()
	if err != nil {
		t.Skipf("mise not usable on the host: %v", err)
	}
	var m []struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &m); err != nil || len(m) == 0 {
		t.Skip("host mise has no installed node")
	}
	return m[0].Version
}

// miseDirs reads the host mise's data directory from `mise doctor --json`.
func miseDirs(t *testing.T, bin string) policy.MiseDirs {
	t.Helper()
	out, _ := exec.Command(bin, "doctor", "--json").Output()
	var doc struct {
		Dirs struct {
			Data string `json:"data"`
		} `json:"dirs"`
	}
	if err := json.Unmarshal(out, &doc); err != nil || !filepath.IsAbs(doc.Dirs.Data) {
		t.Skipf("mise doctor gave no data dir: %v", err)
	}
	return policy.MiseDirs{Data: filepath.Clean(doc.Dirs.Data)}
}

// test:mise-exec-works-in-sandbox (D-381): inside the check sandbox the HOME is
// a run directory, so mise looks for its installs there and, finding none,
// tries to download the project's tools. With the owner's mise data directory
// readable and offline mode set, `mise exec -- node --version` runs the host's
// installed node, and a pinned tool that is not installed fails fast without a
// network attempt. Runs only with FOREMAN_TEST_SRT and FOREMAN_TEST_NODE_DIR,
// and when the host's mise has a node installed.
func TestMiseExecWorksInSandbox(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	misePath, err := exec.LookPath("mise")
	if err != nil {
		t.Skip("mise is not on PATH")
	}
	ver := hostNode(t)
	dirs := miseDirs(t, misePath)
	owner, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	d, err := os.MkdirTemp(testkit.ShortRoot(), "fme")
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
	mustMkdir(t, filepath.Join(home, "db"), run, repo)
	mustWrite(t, filepath.Join(repo, "mise.toml"), "[tools]\nnode = \""+ver+"\"\n")
	in := policy.Inputs{
		SessionRepo: repo, RunTmp: run,
		DenyWrite:  []string{filepath.Join(home, "db")},
		OwnerHome:  owner,
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
		Path:       "/usr/bin:/bin:" + filepath.Dir(misePath),
		Mise:       dirs,
	}
	pol, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute) // hang-guard
	defer cancel()
	runIn := func(script string) (int, string, string) {
		var o, e bytes.Buffer
		ex, err := launcher.Run(ctx, pol, []string{"sh", "-c", "cd " + repo + " && " + script}, launch.IO{Stdout: &o, Stderr: &e})
		if err != nil {
			t.Fatalf("launch: %v", err)
		}
		return ex.Code, o.String(), e.String()
	}
	code, out, errOut := runIn("mise exec -- node --version")
	if want := "v" + ver; code != 0 || strings.TrimSpace(out) != want {
		t.Errorf("mise exec -- node --version: code %d stdout %q stderr %q, want %s", code, out, trim(errOut), want)
	}
	// A pinned tool that is not installed: fail fast, no download attempt.
	mustWrite(t, filepath.Join(repo, "mise.toml"), "[tools]\nnode = \"3.1.4\"\n")
	code, _, errOut = runIn("mise exec -- node --version")
	if code == 0 || strings.Contains(errOut, "tunnel") || strings.Contains(errOut, "error sending request") {
		t.Errorf("missing tool: code %d stderr %q, want a failure without a network attempt", code, trim(errOut))
	}
}
