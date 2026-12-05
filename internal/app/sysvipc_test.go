package app

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

func sysvConfig(t *testing.T, srtSysv string) (string, *schema.Effective, error) {
	t.Helper()
	home := shortHome(t)
	runtime := "secrets_dir = \"/srv/s\"\n[parallel]\nworkers = 3\n[sandbox]\nsrt_path = \"/srv/srt\"\nnode_dir = \"/srv/node\"\n" + srtSysv +
		"read_paths = [\"/srv/go\"]\ndeny_roots = [\"/srv/home\"]\n[session_git]\nname = \"fm\"\nemail = \"fm@users.noreply.example\"\n"
	writeConfig(t, home, map[string]string{
		"runtime.toml":          runtime,
		"roles.toml":            rolesTOML,
		"projects/sandbox.toml": "repo_path = \"/srv/sandbox\"\ngithub_repo = \"acme/sandbox\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n",
		"projects/pg.toml": "repo_path = \"/srv/pg\"\ngithub_repo = \"acme/pg\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n" +
			"[access]\nsysv_ipc = true\n",
	})
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	return home, eff, nil
}

// D-313: access.sysv_ipc reaches the sandbox policy of that project only, and
// sandbox.srt_sysv_path reaches the launcher the daemon builds.
func TestSysvIpcPerProject(t *testing.T) {
	t.Parallel()
	home, eff, _ := sysvConfig(t, "srt_sysv_path = \"/srv/srt-sysv\"\n")
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	for _, pc := range cfg.projectConfigs() {
		in := sessionPolicy(cfg.forProject(pc), home+"/projects/"+pc.Name+"/integrate", home+"/projects/"+pc.Name+"/repo.git", "main")
		if want := pc.Name == "pg"; in.SysvIPC != want {
			t.Errorf("project %s: sandbox SysvIPC %v, want %v", pc.Name, in.SysvIPC, want)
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
	home, eff, _ := sysvConfig(t, "")
	_, err := configFromFiles(home, "/srv/home", eff)
	if err == nil || !strings.Contains(err.Error(), "access.sysv_ipc") || !strings.Contains(err.Error(), "sandbox.srt_sysv_path") {
		t.Fatalf("err %v, want a refusal naming access.sysv_ipc and sandbox.srt_sysv_path", err)
	}
}
