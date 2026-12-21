package window

import (
	"os"
	"path/filepath"
	"strings"
)

// miseShimsFirst fixes the PATH a window inherits from an activated shell
// (D-567). `mise activate` puts installs/<tool>/<version>/bin on PATH for the
// version current where that shell stood; a window keeps it for its whole life,
// so a project checkout that moves to a newer mise.toml still runs the old
// tool. Those entries are dropped and mise's shims directory goes first: a shim
// asks mise at every call, from the process's cwd, which version to run.
// Without mise installs on PATH the environment is returned unchanged.
func miseShimsFirst(e Env, environ []string) []string {
	data := envValue(environ, "MISE_DATA_DIR")
	if data == "" {
		data = filepath.Join(e.UserHome, ".local", "share", "mise")
	}
	installs, shims := filepath.Join(data, "installs")+string(filepath.Separator), filepath.Join(data, "shims")
	var kept []string
	found := false
	for _, dir := range filepath.SplitList(envValue(environ, "PATH")) {
		switch {
		case strings.HasPrefix(dir, installs):
			found = true
		case dir != shims:
			kept = append(kept, dir)
		}
	}
	if !found {
		return environ
	}
	path := strings.Join(append([]string{shims}, kept...), string(os.PathListSeparator))
	return withEnv(environ, map[string]string{"PATH": path}, func(string) bool { return false })
}
