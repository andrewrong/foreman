package window

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/shorttmp"
)

// cacheDirs names the build and package caches a requirement window gets for
// itself, each with its directory below the window's cache.
func cacheDirs() map[string]string {
	return map[string]string{
		"GOCACHE":               shorttmp.WindowGoCacheDir,
		"GOMODCACHE":            "gomod",
		"GOPATH":                "gopath",
		"GOBIN":                 "gobin",
		"UV_CACHE_DIR":          "uv",
		"PIP_CACHE_DIR":         "pip",
		"npm_config_cache":      "npm",
		"npm_config_store_dir":  "pnpm",
		"pnpm_config_store_dir": "pnpm12", // D-547: pnpm 12 spelling, own dir (store layout differs)
		"pnpm_config_cache_dir": "pnpm-meta",
		"YARN_CACHE_FOLDER":     "yarn",
		"CARGO_HOME":            "cargo",
		"XDG_CACHE_HOME":        "xdg",
		"MISE_CACHE_DIR":        "mise",
	}
}

// tmpRoot is runtime.toml tmp_root (D-514) when it is a directory now: the
// window's private TMPDIR and the project's short test directories go there,
// on the RAM disk. A root that is missing (an unmounted RAM disk) is "" and
// the window keeps /tmp instead of failing to open.
func tmpRoot(e Env) string {
	if e.TmpRoot == "" {
		return ""
	}
	r := resolve(e.TmpRoot)
	if st, err := os.Stat(r); err != nil || !st.IsDir() {
		return ""
	}
	return r
}

// privateDirs are the cache and temporary directory of one window of one
// foreman (D-374). Shared caches stay closed: a later real build or another
// session executes what is in them. The temporary directory is short because
// tests put unix sockets under it.
func privateDirs(e Env, id string) (cache, tmp string) {
	root := tmpDir()
	if r := tmpRoot(e); r != "" {
		root = r
	}
	tmp = shorttmp.WindowName(e.Home, id)
	return filepath.Join(shorttmp.WindowCacheRoot(resolve(e.UserHome)), id+"-"+strings.TrimPrefix(tmp, "fw-")),
		filepath.Join(root, tmp)
}

// privateVars points a requirement window's session at its own directories and
// returns them: the sandbox would not let the session create them.
func privateVars(e Env, id string, vars map[string]string) []string {
	cache, tmp := privateDirs(e, id)
	for name, sub := range cacheDirs() {
		vars[name] = filepath.Join(cache, sub)
	}
	vars["TMPDIR"] = tmp
	return []string{cache, tmp}
}

// makeDirs creates a requirement window's cache and temporary directories.
func makeDirs(dirs []string) error {
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("建不了需求窗口的缓存或临时目录：%w", err)
		}
	}
	return nil
}

// liveDir is where the hooks of a window keep what the session has been told
// (D-726): in the window's cache, which its sandbox may write.
func liveDir(e Env, id string) string {
	cache, _ := privateDirs(e, id)
	return filepath.Join(cache, "live")
}
