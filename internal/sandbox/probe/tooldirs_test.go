package probe

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// test:toolchain-dirs-work-in-sandbox (D-383): with the directories each
// installed toolchain names for itself granted read-only, a trivial command of
// each toolchain runs under the real check policy (srt): go, cargo through the
// rustup proxy, uv, and node through mise exec. A toolchain that is not
// installed on the host is skipped. Runs only with FOREMAN_TEST_SRT and
// FOREMAN_TEST_NODE_DIR.
func TestToolchainDirsWorkInSandbox(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	owner, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute) // hang-guard
	defer cancel()
	granted, skipped := policy.DiscoverToolDirs(ctx, policy.SystemProber(owner), []string{"go", "cargo", "rustup", "uv", "mise"}, nil)
	t.Logf("granted %d, skipped %+v", len(granted), skipped)
	var reads []string
	for _, g := range granted {
		reads = append(reads, g.Dir)
	}
	path := "/usr/bin:/bin"
	var misePath string
	for _, tool := range []string{"go", "cargo", "uv", "mise"} {
		if p, err := exec.LookPath(tool); err == nil {
			path += ":" + filepath.Dir(p)
			if tool == "mise" {
				misePath = p
			}
		}
	}
	toolEnv := map[string]string{}
	if rh := rustupHome(ctx); rh != "" {
		toolEnv["RUSTUP_HOME"] = rh
	}
	var mise policy.MiseDirs
	if misePath != "" {
		mise = miseDirs(t, misePath)
	}

	d, err := os.MkdirTemp("/tmp", "fmt")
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
	pol, err := policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run,
		DenyWrite:  []string{filepath.Join(home, "db")},
		OwnerHome:  owner,
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
		Path:       path, ReadPaths: reads, Mise: mise, ToolEnv: toolEnv,
	})
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ tool, script, want string }{
		{"go", "go version", "go version"},
		{"cargo", "cargo --version", "cargo "},
		{"uv", "uv --version", "uv "},
		{"mise", "mise exec -- node --version", "v"},
	}
	for _, c := range cases {
		t.Run(c.tool, func(t *testing.T) {
			if _, err := exec.LookPath(c.tool); err != nil {
				t.Skipf("%s is not installed on the host", c.tool)
			}
			if c.tool == "mise" {
				mustWrite(t, filepath.Join(repo, "mise.toml"), "[tools]\nnode = \""+hostNode(t)+"\"\n")
			}
			var o, e bytes.Buffer
			ex, err := launcher.Run(ctx, pol, []string{"sh", "-c", "cd " + repo + " && " + c.script}, launch.IO{Stdout: &o, Stderr: &e})
			if err != nil {
				t.Fatalf("launch: %v", err)
			}
			if ex.Code != 0 || !strings.HasPrefix(strings.TrimSpace(o.String()), c.want) {
				t.Errorf("%s: code %d stdout %q stderr %q", c.script, ex.Code, o.String(), trim(e.String()))
			}
		})
	}
}

// rustupHome is what `rustup show home` reports, or "" without rustup.
func rustupHome(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "rustup", "show", "home").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
