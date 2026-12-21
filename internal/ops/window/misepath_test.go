package window

import (
	"path/filepath"
	"testing"
)

// D-567: the PATH a window inherits from an activated shell names the mise
// install directory of the version that was current where the shell stood
// (go/1.27.1/bin). The window must resolve tools through mise's shims instead,
// so the project's current mise.toml decides, also after the checkout moves.
func TestWindowPathUsesMiseShims(t *testing.T) {
	for _, id := range []string{"p0-req", "main"} {
		t.Run(id, func(t *testing.T) {
			r := newRig(t)
			data := filepath.Join(r.user, ".local", "share", "mise")
			r.environ = []string{"HERDR_ENV=1", "PATH=" + filepath.Join(data, "installs", "go", "1.27.1", "bin") +
				":/opt/homebrew/bin:" + filepath.Join(data, "installs", "node", "26.15.1", "bin") +
				":/usr/bin:" + filepath.Join(data, "shims") + ":" + filepath.Join(data, "installs-not", "x")}
			r.ok("add", id)
			r.ok("_exec", id)
			want := filepath.Join(data, "shims") + ":/opt/homebrew/bin:/usr/bin:" + filepath.Join(data, "installs-not", "x")
			if got := r.envVar("PATH"); got != want {
				t.Errorf("PATH = %q, want %q", got, want)
			}
		})
	}
}

func TestWindowPathHonoursMiseDataDir(t *testing.T) {
	r := newRig(t)
	data := filepath.Join(r.user, "elsewhere")
	r.environ = []string{"MISE_DATA_DIR=" + data, "PATH=" + filepath.Join(data, "installs", "go", "1.27.1", "bin") + ":/usr/bin"}
	r.ok("add", "main")
	r.ok("_exec", "main")
	if got, want := r.envVar("PATH"), filepath.Join(data, "shims")+":/usr/bin"; got != want {
		t.Errorf("PATH = %q, want %q", got, want)
	}
}

func TestWindowPathUntouchedWithoutMise(t *testing.T) {
	r := newRig(t)
	r.environ = []string{"PATH=/usr/local/go/bin:/usr/bin"}
	r.ok("add", "main")
	r.ok("_exec", "main")
	if got := r.envVar("PATH"); got != "/usr/local/go/bin:/usr/bin" {
		t.Errorf("PATH = %q, want it unchanged", got)
	}
}
