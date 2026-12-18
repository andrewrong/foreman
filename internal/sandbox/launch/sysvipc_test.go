package launch

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

func sysvPolicy(t *testing.T, sysv bool) policy.Policy {
	t.Helper()
	root, err := os.MkdirTemp(testkit.ShortRoot(), "fmv")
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
		Families:   []policy.Family{policy.FamilyGo},
		SysvIPC:    sysv,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// A project with access.sysv_ipc runs under the SysV-IPC srt build; any other
// project keeps the stock srt, and the srt settings argument is the same.
func TestSysvIpcSelectsSrtBuild(t *testing.T) {
	for _, tc := range []struct {
		sysv bool
		want string
	}{{false, "/opt/srt"}, {true, "/opt/srt-sysv"}} {
		fr := &fakeRunner{}
		p := sysvPolicy(t, tc.sysv)
		if _, err := (Launcher{SrtPath: "/opt/srt", SrtSysvPath: "/opt/srt-sysv", Runner: fr}).Run(context.Background(), p, []string{"true"}, IO{}); err != nil {
			t.Fatal(err)
		}
		if got := fr.got[0].Path; got != tc.want {
			t.Errorf("sysv_ipc=%v: started %q, want %q", tc.sysv, got, tc.want)
		}
		if len(fr.got[0].Args) < 2 || fr.got[0].Args[1] != p.SettingsPath() {
			t.Errorf("sysv_ipc=%v: args %q lack the settings path", tc.sysv, fr.got[0].Args)
		}
	}
}

// No silent downgrade: sysv_ipc without the SysV-IPC srt build is refused.
func TestSysvIpcWithoutBuildRefused(t *testing.T) {
	fr := &fakeRunner{}
	_, err := (Launcher{SrtPath: "/opt/srt", Runner: fr}).Run(context.Background(), sysvPolicy(t, true), []string{"true"}, IO{})
	if err == nil || !strings.Contains(err.Error(), "srt_sysv_path") {
		t.Fatalf("err %v, want a refusal naming sandbox.srt_sysv_path", err)
	}
	if len(fr.got) != 0 {
		t.Errorf("process started under the stock srt: %+v", fr.got)
	}
}

// The SysV-IPC srt path is resolved like srt_path (startup self-check).
func TestSysvIpcBuildResolved(t *testing.T) {
	if _, err := (Launcher{SrtPath: os.Args[0], SrtSysvPath: "/nonexistent/srt-sysv"}).Resolve(); err == nil || !strings.Contains(err.Error(), "srt sysv") {
		t.Fatalf("err %v, want a missing srt sysv path error", err)
	}
}
