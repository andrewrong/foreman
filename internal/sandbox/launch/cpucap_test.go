package launch

import (
	"context"
	"os"
	"path/filepath"
	"slices"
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
		{[]string{"node", "--test", "a.test.js"}, []string{"node", "--test", "--test-concurrency=3", "a.test.js"}, nil},
		{[]string{"/bin/sh", "-c", "exec npx tsx --test --test-concurrency=16"}, []string{"/bin/sh", "-c", "exec npx tsx --test --test-concurrency=3"}, nil},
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
		if v := testkit.EnvValue(fr.got[0].Env, "NODE_OPTIONS"); v != "" {
			t.Errorf("%q: NODE_OPTIONS = %q, want none", c.argv, v)
		}
	}
	fr := &fakeRunner{}
	bare := capPolicy(t, func(in *policy.Inputs) { in.GoMaxProcs = 0 })
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), bare, []string{"go", "test", "-p", "16"}, IO{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"CARGO_BUILD_JOBS", "RUST_TEST_THREADS", "PYTEST_XDIST_AUTO_NUM_WORKERS"} {
		if v := testkit.EnvValue(fr.got[0].Env, name); v != "" {
			t.Errorf("without a budget: %s = %q", name, v)
		}
	}
}

// D-735: a lower value the project's tool environment or its own cargo config
// sets stays.
func TestLaunchKeepsLowerProjectLimits(t *testing.T) {
	p := capPolicy(t, func(in *policy.Inputs) {
		in.ToolEnv = map[string]string{"RUST_TEST_THREADS": "1", "CARGO_BUILD_JOBS": "64"}
	})
	env := p.Env()
	if a, b := testkit.EnvValue(env, "RUST_TEST_THREADS"), testkit.EnvValue(env, "CARGO_BUILD_JOBS"); a != "1" || b != "3" {
		t.Errorf("RUST_TEST_THREADS %q CARGO_BUILD_JOBS %q, want 1 3", a, b)
	}
	crate := filepath.Join(p.SessionRepo(), "core")
	if err := os.MkdirAll(filepath.Join(crate, ".cargo"), 0o700); err != nil {
		t.Fatal(err)
	}
	testkit.WriteFileMode(t, filepath.Join(crate, ".cargo", "config.toml"), "[build]\njobs = 1\n", 0o600)
	fr := &fakeRunner{}
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), p, []string{"cargo", "test"}, IO{Dir: "core"}); err != nil {
		t.Fatal(err)
	}
	if v := testkit.EnvValue(fr.got[0].Env, "CARGO_BUILD_JOBS"); v != "" {
		t.Errorf("CARGO_BUILD_JOBS = %q over the crate's jobs = 1", v)
	}
	if v := testkit.EnvValue(fr.got[0].Env, "NEXTEST_TEST_THREADS"); v != "3" {
		t.Errorf("NEXTEST_TEST_THREADS = %q, want 3", v)
	}
}
