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
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:project-tools-work-in-sandbox (D-383): for every managed project (the
// mirrors under FOREMAN_TEST_HOME) every tool of the tool set derived from its
// default branch that mise declares, and every system tool, resolves and starts
// under the real check policy (srt) of that project, the mise tools coming from
// the project's own mise.toml and nothing else granted. A tool it runs that
// mise does not declare is logged with the hint, not probed. A failure names
// the project and tool. Runs only with FOREMAN_TEST_SRT, FOREMAN_TEST_NODE_DIR
// and FOREMAN_TEST_HOME.
func TestProjectToolsWorkInSandbox(t *testing.T) {
	srt := envOrSkip(t, "FOREMAN_TEST_SRT")
	nodeDir := envOrSkip(t, "FOREMAN_TEST_NODE_DIR")
	fhome := envOrSkip(t, "FOREMAN_TEST_HOME")
	owner, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	mirrors, _ := filepath.Glob(filepath.Join(fhome, "projects", "*", "repo.git"))
	if len(mirrors) == 0 {
		t.Skip("no project mirrors")
	}
	launcher, err := launch.Launcher{SrtPath: srt, NodeDir: nodeDir}.Resolve()
	if err != nil {
		t.Fatal(err)
	}
	var mise policy.MiseDirs
	misePath, _ := exec.LookPath("mise")
	if misePath != "" {
		mise = miseDirs(t, misePath)
	}
	for _, m := range mirrors {
		project := filepath.Base(filepath.Dir(m))
		t.Run(project, func(t *testing.T) {
			probeProject(t, project, m, owner, misePath, fhome, mise, launcher)
		})
	}
}

// projectEnv is what the session of one project gets.
type projectEnv struct {
	path      string
	reads     []string
	toolEnv   map[string]string
	miseTools []string // tools mise provides and that resolved on this host
}

func probeProject(t *testing.T, project, mirror, owner, misePath, fhome string, mise policy.MiseDirs, launcher launch.Launcher) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute) // hang-guard
	defer cancel()
	git := func(args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"--git-dir", mirror}, args...)...).Output()
		return string(out), err
	}
	listing, err := git("ls-tree", "-r", "--name-only", "HEAD")
	if err != nil {
		t.Skipf("no HEAD in the mirror: %v", err)
	}
	files := strings.Fields(listing)
	tree := policy.ToolTree{Files: files, Read: func(p string) (string, error) { return git("cat-file", "blob", "HEAD:"+p) }}
	uses := policy.ToolUses(tree, nil)
	for _, u := range policy.CheckTools(uses) {
		t.Logf("%s: %s (named by %s)", project, u.Hint(), u.Via)
	}

	d, err := os.MkdirTemp(testkit.ShortRoot(), "fmp")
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
	writeMiseFiles(t, files, repo, git)
	pe := sessionEnv(ctx, t, project, uses, misePath, filepath.Join(root, "empty.toml"), repo)
	pol, err := policy.New(policy.Inputs{
		SessionRepo: repo, RunTmp: run, DenyWrite: []string{filepath.Join(home, "db")}, OwnerHome: owner,
		SessionGit: policy.SessionGit{Name: "Session", Email: allowlistEmail, DefaultBranch: "main"},
		Path:       pe.path, ReadPaths: pe.reads, Mise: mise, ToolEnv: pe.toolEnv,
		LangCaches: map[string]string{"npm_config_cache": "npm"}, LocalBind: true, // the fleet projects set access.local_bind (D-103)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range uses {
		if !probable(t, u, pe.miseTools) {
			continue
		}
		t.Run(u.Tool, func(t *testing.T) {
			var o, e bytes.Buffer
			script := "cd " + repo + " && command -v " + u.Tool + " >/dev/null && { " + u.Tool + " --version || " + u.Tool + " version || " + u.Tool + " -V || { " + u.Tool + " --help >/dev/null 2>&1; rc=$?; [ $rc -lt 126 ]; }; }"
			ex, err := launcher.Run(ctx, pol, []string{"sh", "-c", script}, launch.IO{Stdout: &o, Stderr: &e})
			if err != nil {
				t.Fatalf("launch: %v", err)
			}
			if ex.Code != 0 {
				t.Errorf("%s (%s): code %d stdout %q stderr %q", u.Tool, u.Source, ex.Code, trim(o.String()), trim(e.String()))
			}
		})
	}
	t.Run("real commands", func(t *testing.T) {
		cmds := realCommands(files, tree.Read)
		probeRealCommands(ctx, t, pol, launcher, mirror, repo, run, latestCacheMaster(fhome, project), cmds)
	})
}

// writeMiseFiles copies the project's mise declarations into the session repo.
func writeMiseFiles(t *testing.T, files []string, repo string, git func(...string) (string, error)) {
	t.Helper()
	for _, f := range files {
		if base := filepath.Base(f); base == "mise.toml" || base == ".mise.toml" || base == ".tool-versions" {
			if body, err := git("cat-file", "blob", "HEAD:"+f); err == nil {
				mustMkdir(t, filepath.Join(repo, filepath.Dir(f)))
				mustWrite(t, filepath.Join(repo, f), body)
			}
		}
	}
}

// sessionEnv builds the PATH, reads and tool env of one project's session:
// the mise toolchain of its own mise.toml and the system directories.
func sessionEnv(ctx context.Context, t *testing.T, project string, uses []policy.ToolUse, misePath, emptyCfg, repo string) projectEnv {
	t.Helper()
	pe := projectEnv{path: "/usr/bin:/bin", toolEnv: map[string]string{}}
	if misePath != "" {
		pe.path += ":" + filepath.Dir(misePath)
	}
	if rh := rustupHome(ctx); rh != "" {
		pe.toolEnv["RUSTUP_HOME"] = rh
	}
	var declared []string
	for _, u := range uses {
		if u.Mise {
			declared = append(declared, u.Tool)
		}
	}
	if len(declared) > 0 && misePath != "" {
		src := launch.Mise{Bin: misePath, EmptyConfig: emptyCfg, ToolEnv: []string{"RUSTUP_HOME"}}
		if tc, err := src.Toolchain(ctx, repo); err != nil {
			t.Logf("mise tools of %s not usable on this host (%v); their probes are skipped", project, err)
		} else {
			pe.miseTools = declared
			pe.path = strings.Join(tc.Path, ":") + ":" + pe.path
			pe.reads = append(pe.reads, tc.Read...)
			for k, v := range tc.Env {
				pe.toolEnv[k] = v
			}
		}
	}
	return pe
}

// probable says whether the host can run the tool under this test.
func probable(t *testing.T, u policy.ToolUse, miseTools []string) bool {
	t.Helper()
	if strings.Contains(u.Tool, ":") || u.Tool == "rust" {
		return false // a mise key (backend or alias), not a command; its binaries are probed by name
	}
	if u.Mise {
		return contains(miseTools, u.Tool)
	}
	return policy.SystemTool(u.Tool) // anything else is undeclared: reported, never granted
}

func contains(ss []string, s string) bool {
	for _, x := range ss {
		if x == s {
			return true
		}
	}
	return false
}

// rustupHome is what `rustup show home` reports, or "" without rustup.
func rustupHome(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "rustup", "show", "home").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
