package app

import (
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/testkit"
)

// test:tmp-root-reaches-daemon-config (D-499): runtime.toml tmp_root reaches Config.
func TestTmpRootReachesDaemonConfig(t *testing.T) {
	home := shortHome(t)
	testkit.WriteFiles(t, filepath.Join(home, "config"), map[string]string{"runtime.toml": "tmp_root = \"/ram\"\n" + modelTestRuntime, "roles.toml": rolesTOML,
		"projects/demo.toml": "repo_path = \"/srv/demo\"\ngithub_repo = \"acme/widgets\"\ndefault_branch = \"main\"\nl0 = [[\"go\", \"test\", \"./...\"]]\n"})
	eff, err := schema.Load(home)
	if cfg, err2 := configFromFiles(home, "/srv/home", eff); err != nil || err2 != nil || cfg.TmpRoot != "/ram" {
		t.Fatalf("Config.TmpRoot = %q, %v, %v; want /ram", cfg.TmpRoot, err, err2)
	}
}
