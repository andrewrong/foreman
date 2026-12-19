package schema

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// D-536: tools.post_install is an optional argv; unset means no hook, and the
// program is an absolute path with no empty element (it is run without a shell
// or a PATH search).
// test:tools-post-install-config
func TestToolsPostInstallConfig(t *testing.T) {
	home := t.TempDir()
	writeOwner(t, home, nil)
	e, err := Load(home)
	if err != nil || len(e.Runtime.Tools.PostInstall) != 0 {
		t.Fatalf("defaults: %+v, %v; want no hook", e.Runtime.Tools, err)
	}
	p := filepath.Join(home, Dir, RuntimeFile)
	b, _ := os.ReadFile(p)
	os.WriteFile(p, append(b, []byte("[tools]\npost_install = [\"/srv/hooks/relink\", \"--fast\"]\n")...), 0o600)
	e, err = Load(home)
	if err != nil || !reflect.DeepEqual(e.Runtime.Tools.PostInstall, []string{"/srv/hooks/relink", "--fast"}) {
		t.Fatalf("from the file: %+v, %v", e.Runtime.Tools, err)
	}
	for _, bad := range []string{"post_install = [\"relink\"]", "post_install = [\"\"]", "post_install = [\"/srv/relink\", \"\"]"} {
		writeOwner(t, home, nil)
		b, _ := os.ReadFile(p)
		os.WriteFile(p, append(b, []byte("[tools]\n"+bad+"\n")...), 0o600)
		if _, err := Load(home); err == nil || !strings.Contains(err.Error(), "tools.post_install") {
			t.Errorf("%s: %v, want a tools.post_install error", bad, err)
		}
	}
}
