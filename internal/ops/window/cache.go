package window

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

// cacheDirs names the build and package caches a requirement window gets for
// itself, each with its directory below the window's cache.
func cacheDirs() map[string]string {
	return map[string]string{
		"GOCACHE":              "go-build",
		"GOMODCACHE":           "gomod",
		"GOPATH":               "gopath",
		"GOBIN":                "gobin",
		"UV_CACHE_DIR":         "uv",
		"PIP_CACHE_DIR":        "pip",
		"npm_config_cache":     "npm",
		"npm_config_store_dir": "pnpm",
		"YARN_CACHE_FOLDER":    "yarn",
		"CARGO_HOME":           "cargo",
		"XDG_CACHE_HOME":       "xdg",
		"MISE_CACHE_DIR":       "mise",
	}
}

// privateDirs are the cache and temporary directory of one window of one
// foreman (D-374). Shared caches stay closed: a later real build or another
// session executes what is in them. The temporary directory is short because
// tests put unix sockets under it.
func privateDirs(e Env, id string) (cache, tmp string) {
	sum := sha256.Sum256([]byte(e.Home + "\x00" + id))
	name := fmt.Sprintf("%x", sum[:4])
	return filepath.Join(resolve(e.UserHome), "Library", "Caches", "foreman-window", id+"-"+name),
		filepath.Join(tmpDir(), "fw-"+name)
}

// usePrivateDirs creates a requirement window's directories, which the sandbox
// would not let the session create, and points the session at them.
func usePrivateDirs(e Env, id string, vars map[string]string) error {
	cache, tmp := privateDirs(e, id)
	for _, d := range []string{cache, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return fmt.Errorf("建不了需求窗口的缓存或临时目录：%w", err)
		}
	}
	for name, sub := range cacheDirs() {
		vars[name] = filepath.Join(cache, sub)
	}
	vars["TMPDIR"] = tmp
	return nil
}
