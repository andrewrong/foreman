package nodemods

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// NpmRoot reports whether one of the warm commands installs with npm ci (the
// rewritten form of npm install --frozen-lockfile).
func NpmRoot(commands [][]string) bool {
	for _, argv := range commands {
		if len(argv) > 1 && filepath.Base(argv[0]) == "npm" && argv[1] == "ci" {
			return true
		}
	}
	return false
}

// plainNpmCi reports whether argv is `npm ci` with none but the flags that
// change nothing about its result.
func plainNpmCi(argv []string) bool {
	if len(argv) < 2 || filepath.Base(argv[0]) != "npm" || argv[1] != "ci" {
		return false
	}
	for _, a := range argv[2:] {
		switch a {
		case "--offline", "--prefer-offline", "--no-audit", "--no-fund":
		default:
			return false
		}
	}
	return true
}

// ToolIdentity names the npm and node the PATH of env resolves to: the real file
// of each with its size and time. "" when npm is not found, which turns the whole
// feature off for that Run.
func ToolIdentity(env []string) string {
	dirs := ""
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			dirs = v
		}
	}
	var parts []string
	for _, name := range []string{"npm", "node"} {
		id := onPath(dirs, name)
		if id == "" && name == "npm" {
			return ""
		}
		parts = append(parts, id)
	}
	return strings.Join(parts, "|")
}

func onPath(dirs, name string) string {
	for _, d := range filepath.SplitList(dirs) {
		if d == "" {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(d, name))
		if err != nil {
			continue
		}
		if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0 {
			return fmt.Sprintf("%s=%s:%d:%d", name, real, fi.Size(), fi.ModTime().UnixNano())
		}
	}
	return ""
}

// TryCloneNpm replaces a plain `npm ci` of the prepare step in root by CloneNpm
// from the warmed version ver; true means the command is not to run. Any reason
// it cannot is logged to out (the command's stdout) and the install runs as before.
func TryCloneNpm(ver, checkout, root string, argv, env []string, clone func(src, dst string) error, out io.Writer) bool {
	if !plainNpmCi(argv) {
		return false
	}
	root = path.Clean(filepath.ToSlash(root))
	err := CloneNpm(ver, checkout, root, ToolIdentity(env), clone)
	switch {
	case err == nil:
		if out != nil {
			fmt.Fprintln(out, "foreman: node_modules cloned from the warm cache; npm ci skipped")
		}
		return true
	case errors.Is(err, ErrNoUnit):
		return false
	}
	slog.Warn("npm clone not used", "root", root, "reason", err.Error())
	if out != nil {
		fmt.Fprintf(out, "foreman: node_modules clone not used (%v); running npm ci\n", err)
	}
	return false
}
