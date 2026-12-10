package app

import (
	"strings"
	"testing"
)

// D-313: access.sysv_ipc reaches the sandbox policy of that project only, and
// sandbox.srt_sysv_path reaches the launcher the daemon builds.
func TestSysvIpcPerProject(t *testing.T) {
	t.Parallel()
	home, cfg, err := projectsConfig(t, "srt_sysv_path = \"/srv/srt-sysv\"\n", map[string]string{"sandbox": "", "pg": "[access]\nsysv_ipc = true\n"})
	if err != nil {
		t.Fatal(err)
	}
	for name, in := range projectPolicies(home, cfg) {
		if want := name == "pg"; in.SysvIPC != want {
			t.Errorf("project %s: sandbox SysvIPC %v, want %v", name, in.SysvIPC, want)
		}
	}
	if cfg.SrtSysvPath != "/srv/srt-sysv" {
		t.Errorf("Config.SrtSysvPath %q", cfg.SrtSysvPath)
	}
}

// D-313: a project asking for SysV IPC while the owner configured no SysV-IPC
// srt build is a start refusal naming both keys, not a silent downgrade.
func TestSysvIpcWithoutSrtBuildRefusedAtStart(t *testing.T) {
	t.Parallel()
	_, _, err := projectsConfig(t, "", map[string]string{"pg": "[access]\nsysv_ipc = true\n"})
	if err == nil || !strings.Contains(err.Error(), "access.sysv_ipc") || !strings.Contains(err.Error(), "sandbox.srt_sysv_path") {
		t.Fatalf("err %v, want a refusal naming access.sysv_ipc and sandbox.srt_sysv_path", err)
	}
}
