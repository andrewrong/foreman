package launch

import (
	"context"
	"os"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:launch-spec-carries-js-worker-cap (D-607): the process a launcher starts
// for a run (session, L0, acceptance command: all go through Launcher) gets the
// project's CPU budget as VITEST_MAX_WORKERS next to GOMAXPROCS, and a caller's
// ExtraEnv cannot raise it. The same holds for FOREMAN_CPU_SHARE (D-730).
func TestLaunchSpecCarriesJsWorkerCap(t *testing.T) {
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fml")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(root) })
	for _, d := range []string{"/repo", "/run", "/home"} {
		if err := os.MkdirAll(root+d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	p, err := policy.New(policy.Inputs{
		SessionRepo: root + "/repo", RunTmp: root + "/run", ForemanHome: root + "/home", Path: "/usr/bin",
		SessionGit: policy.SessionGit{Name: "n", Email: "n@users.noreply.example", DefaultBranch: "main"},
		Families:   []policy.Family{policy.FamilyGo}, GoMaxProcs: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	fr := &fakeRunner{}
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), p, []string{"/bin/x"}, IO{}); err != nil {
		t.Fatal(err)
	}
	if got := testkit.EnvValue(fr.got[0].Env, "VITEST_MAX_WORKERS"); got != "3" {
		t.Errorf("VITEST_MAX_WORKERS = %q, want 3", got)
	}
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), p, []string{"/bin/x"}, IO{ExtraEnv: map[string]string{"VITEST_MAX_WORKERS": "64"}}); err == nil {
		t.Error("ExtraEnv VITEST_MAX_WORKERS override accepted")
	}
	if got := testkit.EnvValue(fr.got[0].Env, "FOREMAN_CPU_SHARE"); got != "3" {
		t.Errorf("FOREMAN_CPU_SHARE = %q, want 3", got)
	}
	if _, err := (Launcher{PassThrough: true, Runner: fr}).Run(context.Background(), p, []string{"/bin/x"}, IO{ExtraEnv: map[string]string{"FOREMAN_CPU_SHARE": "64"}}); err == nil {
		t.Error("ExtraEnv FOREMAN_CPU_SHARE override accepted")
	}
}
