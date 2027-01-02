package launch

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// capPolicy is a policy with a CPU share of 3, on a short root.
func capPolicy(t *testing.T, mods ...func(*policy.Inputs)) policy.Policy {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmc")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, d := range []string{"/repo", "/run", "/home"} {
		if err := os.MkdirAll(root+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	in := policy.Inputs{
		SessionRepo: root + "/repo", RunTmp: root + "/run", ForemanHome: root + "/home", Path: "/usr/bin:/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"},
		Families:   []policy.Family{policy.FamilyGo}, GoMaxProcs: 3,
	}
	for _, m := range mods {
		m(&in)
	}
	p, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// D-735: what the sandbox receives for a test command of each language carries
// the share, and an explicit higher parallelism in it is lowered.
func TestLaunchCapsTestParallelism(t *testing.T) {
	p := capPolicy(t)
	for _, c := range []struct {
		argv, want []string
		env        []string
	}{
		{[]string{"go", "test", "-p", "16", "./pkg"}, []string{"go", "test", "-p", "3", "./pkg"}, []string{"GOMAXPROCS"}},
		{[]string{"cargo", "test", "--jobs=16"}, []string{"cargo", "test", "--jobs=3"}, []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS", "NEXTEST_TEST_THREADS"}},
		{[]string{"pytest", "-n", "16"}, []string{"pytest", "-n", "3"}, []string{"PYTEST_XDIST_AUTO_NUM_WORKERS"}},
		{[]string{"npm", "test"}, []string{"npm", "test"}, []string{"FOREMAN_CPU_SHARE"}},
	} {
		fr := &fakeRunner{}
		if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), p, c.argv, IO{}); err != nil {
			t.Fatal(err)
		}
		got := append([]string{fr.got[0].Path}, fr.got[0].Args...)
		if !slices.Equal(got, c.want) {
			t.Errorf("argv %q, want %q", got, c.want)
		}
		for _, name := range c.env {
			if v := testkit.EnvValue(fr.got[0].Env, name); v != "3" {
				t.Errorf("%q: %s = %q, want 3", c.argv, name, v)
			}
		}
		if v := testkit.EnvValue(fr.got[0].Env, "NODE_OPTIONS"); !strings.HasPrefix(v, "--require ") {
			t.Errorf("%q: NODE_OPTIONS = %q", c.argv, v)
		}
	}
	fr := &fakeRunner{}
	bare := capPolicy(t, func(in *policy.Inputs) { in.GoMaxProcs = 0 })
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), bare, []string{"go", "test", "-p", "16"}, IO{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS", "PYTEST_XDIST_AUTO_NUM_WORKERS", "NODE_OPTIONS"} {
		if v := testkit.EnvValue(fr.got[0].Env, name); v != "" {
			t.Errorf("without a budget: %s = %q", name, v)
		}
	}
}

// D-735: a lower value the project's tool environment sets stays, and its own
// NODE_OPTIONS are kept.
func TestLaunchKeepsLowerToolEnv(t *testing.T) {
	p := capPolicy(t, func(in *policy.Inputs) {
		in.ToolEnv = map[string]string{"RUST_TEST_THREADS": "1", "CARGO_BUILD_JOBS": "64", "NODE_OPTIONS": "--no-warnings"}
	})
	env := p.Env()
	if a, b := testkit.EnvValue(env, "RUST_TEST_THREADS"), testkit.EnvValue(env, "CARGO_BUILD_JOBS"); a != "1" || b != "3" {
		t.Errorf("RUST_TEST_THREADS %q CARGO_BUILD_JOBS %q, want 1 3", a, b)
	}
	if v := testkit.EnvValue(env, "NODE_OPTIONS"); !strings.HasPrefix(v, "--no-warnings --require ") {
		t.Errorf("NODE_OPTIONS = %q", v)
	}
}

// D-735: node has no variable for --test-concurrency; the file NODE_OPTIONS
// preloads gives it to every test runner the command starts, one behind an npm
// script included.
func TestLaunchCapsNodeTestConcurrency(t *testing.T) {
	out, err := exec.Command("node", "-p", "process.execPath").Output()
	if err != nil {
		t.Skip("no node")
	}
	node := strings.TrimSpace(string(out))
	p := capPolicy(t)
	seen := filepath.Join(p.SessionRepo(), "seen")
	testkit.WriteFileMode(t, filepath.Join(p.SessionRepo(), "a.test.js"),
		"require('node:fs').appendFileSync('seen', process.execArgv.filter(a => a.startsWith('--test-concurrency=')).join() + '\\n')\n", 0o600)
	for _, c := range []struct{ flag, want string }{
		{"", "--test-concurrency=3"},
		{"--test-concurrency=16", "--test-concurrency=3"},
		{"--test-concurrency 2", "--test-concurrency=2"},
	} {
		os.Remove(seen)
		// sh -c stands for the npm script that hides node from the argv.
		var log strings.Builder
		exit, err := (Launcher{PassThrough: true}).Run(context.Background(), p,
			[]string{"/bin/sh", "-c", "exec " + node + " --test " + c.flag + " a.test.js"}, IO{Stdout: &log, Stderr: &log})
		if err != nil || exit.Code != 0 {
			t.Fatalf("%q: %v %+v\n%s", c.flag, err, exit, log.String())
		}
		got, _ := os.ReadFile(seen)
		if strings.TrimSpace(string(got)) != c.want {
			t.Errorf("%q: the test runner ran with %q, want %s", c.flag, got, c.want)
		}
	}
}
