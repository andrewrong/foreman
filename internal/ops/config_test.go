package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func loadText(t *testing.T, text string) error {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ConfigFile), []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := Load(dir)
	return err
}

func TestOpsConfigRejectsAbsolutePaths(t *testing.T) {
	head := "schema = \"foreman.ops/1\"\n"
	root := "/" + "opt/tool" // an absolute path, assembled at run time
	for name, text := range map[string]string{
		"step argv":   head + "[[verify.step]]\nname = \"x\"\nrun = [\"" + root + "/bin\"]\n",
		"when prefix": head + "[[verify.suite]]\nname = \"x\"\npackages = [\"./a\"]\nwhen = [\"" + root + "\"]\n",
		"allow file":  head + "[privacy]\nallow = \"" + root + "/allow.yaml\"\n",
		"literals":    head + "[privacy]\nliterals = [\"someone\"]\n",
		"pattern":     head + "[verify]\nalways = [\"a/...\"]\n",
	} {
		if err := loadText(t, text); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if err := loadText(t, head+"[verify]\nalways = [\"./a/...\"]\n"); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}

func TestOpsConfigRejectsUnknownKeys(t *testing.T) {
	err := loadText(t, "schema = \"foreman.ops/1\"\nbse = \"main\"\n")
	if err == nil || !strings.Contains(err.Error(), "bse") {
		t.Fatalf("unknown key: %v", err)
	}
	if err := loadText(t, "schema = \"foreman.ops/9\"\n"); err == nil {
		t.Fatal("wrong schema accepted")
	}
}
