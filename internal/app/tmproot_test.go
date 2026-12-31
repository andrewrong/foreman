package app

import (
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:tmp-root-reaches-daemon-config (D-499): runtime.toml tmp_root reaches Config.
func TestTmpRootReachesDaemonConfig(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"runtime.toml": "tmp_root = \"/ram\"\n" + modelTestRuntime, "roles.toml": rolesTOML,
		"projects/demo.toml": "repo_path = \"/srv/demo\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n"})
	if cfg := loadConfig(t, home); cfg.TmpRoot != "/ram" {
		t.Fatalf("Config.TmpRoot = %q; want /ram", cfg.TmpRoot)
	}
}

// runtime.toml [resources] model_quota_floor_percent reaches Config (the gate floor of RES-MODEL).
func TestModelQuotaFloorReachesDaemonConfig(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"runtime.toml": modelTestRuntime + "[resources]\nmodel_quota_floor_percent = 5\n", "roles.toml": rolesTOML,
		"projects/demo.toml": "repo_path = \"/srv/demo\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n"})
	if cfg := loadConfig(t, home); cfg.ModelQuotaFloorPct != 5 {
		t.Fatalf("Config.ModelQuotaFloorPct = %d; want 5", cfg.ModelQuotaFloorPct)
	}
}

// test:model-map-reaches-daemon-config (D-582): runtime.toml [models] reaches
// Config as the environment variables claude reads.
func TestModelMapReachesDaemonConfig(t *testing.T) {
	t.Parallel()
	home := shortHome(t)
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"runtime.toml": modelTestRuntime + "[models]\nsonnet = \"claude-sonnet-5-6\"\n", "roles.toml": rolesTOML,
		"projects/demo.toml": "repo_path = \"/srv/demo\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n"})
	cfg := loadConfig(t, home)
	if len(cfg.ModelEnv) != 1 || cfg.ModelEnv["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "claude-sonnet-5-6" {
		t.Fatalf("Config.ModelEnv = %v; want only the sonnet mapping", cfg.ModelEnv)
	}
}

// loadConfig is the daemon's Config of the files under home/config.
func loadConfig(t *testing.T, home string) Config {
	t.Helper()
	eff, err := schema.Load(home)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := configFromFiles(home, "/srv/home", eff)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}
