package probe

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// realCmd is a command a project's L0 or acceptance runs, derived from its
// files. summary, when set, is a line of output that proves the tool itself
// started (a test runner got as far as its report): the exit code is the
// project's own business, since its tests may genuinely fail.
type realCmd struct {
	argv    []string
	summary string
}

var nodeTestFileRE = regexp.MustCompile(`^tests?/[^/]+\.test\.(?:ts|js|mjs)$`)

// realCommands derives, from a project's tracked files, the commands its check
// would run that go beyond `--version`: a node project that tests with tsx gets
// `npm ci --offline` and `npx tsx --test` on one test file (R-pi-agent-lab-17:
// the tool started, the sandbox must not stop its runner).
func realCommands(files []string, read func(string) (string, error)) []realCmd {
	if !contains(files, "package.json") || !contains(files, "package-lock.json") {
		return nil
	}
	pkg, err := read("package.json")
	if err != nil {
		return nil
	}
	var p struct {
		Deps    map[string]string `json:"dependencies"`
		DevDeps map[string]string `json:"devDependencies"`
	}
	if json.Unmarshal([]byte(pkg), &p) != nil {
		return nil
	}
	_, dev := p.DevDeps["tsx"]
	_, dep := p.Deps["tsx"]
	if !dev && !dep {
		return nil
	}
	var tests []string
	for _, f := range files {
		if nodeTestFileRE.MatchString(f) {
			tests = append(tests, f)
		}
	}
	if len(tests) == 0 {
		return nil
	}
	sort.Strings(tests)
	return []realCmd{
		{argv: []string{"npm", "ci", "--offline", "--ignore-scripts"}},
		{argv: []string{"npx", "tsx", "--test", tests[0]}, summary: "tests "},
	}
}

// latestCacheMaster is the project's newest warm cache master under the
// service home ("" when it has none).
func latestCacheMaster(fhome, project string) string {
	ms, _ := filepath.Glob(filepath.Join(fhome, "cache", project, "v-*"))
	sort.Slice(ms, func(i, j int) bool {
		a, _ := os.Stat(ms[i])
		b, _ := os.Stat(ms[j])
		return a != nil && b != nil && a.ModTime().After(b.ModTime())
	})
	if len(ms) == 0 {
		return ""
	}
	return ms[0]
}

// probeRealCommands checks the project out into the session repo, gives the run
// a clone of the project's warm npm cache and runs the derived commands under
// the real policy. It skips quietly when nothing is derivable or no cache is warm.
func probeRealCommands(ctx context.Context, t *testing.T, pol policy.Policy, launcher launch.Launcher, mirror, repo, run, master string, cmds []realCmd) {
	t.Helper()
	if len(cmds) == 0 {
		return
	}
	if master == "" || !dirExists(filepath.Join(master, "npm")) {
		t.Skip("no warm npm cache for the project")
	}
	var tarOut bytes.Buffer
	arch := exec.CommandContext(ctx, "git", "--git-dir", mirror, "archive", "HEAD")
	arch.Stdout = &tarOut
	if err := arch.Run(); err != nil {
		t.Skipf("cannot archive HEAD: %v", err)
	}
	untar := exec.CommandContext(ctx, "tar", "-x", "-C", repo)
	untar.Stdin = &tarOut
	if err := untar.Run(); err != nil {
		t.Fatalf("check out: %v", err)
	}
	// A clone of the master, like the run's own clone of the cache (D-135); a
	// plain copy when the volumes differ and cloning is impossible.
	if out, err := exec.CommandContext(ctx, "cp", "-Rc", filepath.Join(master, "npm"), filepath.Join(run, "npm")).CombinedOutput(); err != nil {
		_ = os.RemoveAll(filepath.Join(run, "npm"))
		if out, err = exec.CommandContext(ctx, "cp", "-R", filepath.Join(master, "npm"), filepath.Join(run, "npm")).CombinedOutput(); err != nil {
			t.Fatalf("copy npm cache: %v %s", err, trim(string(out)))
		}
	}
	for _, c := range cmds {
		var o, e bytes.Buffer
		ex, err := launcher.Run(ctx, pol, append([]string{"sh", "-c", "cd " + repo + " && exec \"$@\"", "sh"}, c.argv...), launch.IO{Stdout: &o, Stderr: &e})
		if err != nil {
			t.Fatalf("launch %v: %v", c.argv, err)
		}
		all := o.String() + e.String()
		if c.summary == "" && ex.Code != 0 {
			t.Fatalf("%s: code %d: %s", path.Base(c.argv[0])+" "+c.argv[1], ex.Code, trim(all))
		}
		if c.summary != "" && !strings.Contains(all, c.summary) {
			t.Fatalf("%v did not reach its report (code %d): %s", c.argv, ex.Code, trim(all))
		}
		t.Logf("%v: code %d", c.argv, ex.Code)
	}
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
