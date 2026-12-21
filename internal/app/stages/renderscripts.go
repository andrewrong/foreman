package stages

import (
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxRenderScripts = 8
	maxRenderDepth   = 5
)

// renderScripts lists the project's own screenshot or render scripts in the
// checkout (D-564), so a session that must render a page can follow the
// project's route instead of guessing. Dependency, build and VCS directories
// are skipped; the result is sorted and capped.
func renderScripts(repo string) []string {
	if repo == "" {
		return nil
	}
	var out []string
	_ = filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(repo, p)
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", ".git", "dist", "build", "vendor", "target", ".venv":
				return filepath.SkipDir
			}
			if rel != "." && strings.Count(rel, string(filepath.Separator)) >= maxRenderDepth {
				return filepath.SkipDir
			}
			return nil
		}
		name := strings.ToLower(d.Name())
		if !d.Type().IsRegular() || !(strings.Contains(name, "shot") || strings.Contains(name, "render")) {
			return nil
		}
		switch filepath.Ext(name) {
		case ".ts", ".js", ".mjs", ".cjs", ".py", ".sh":
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	slices.Sort(out)
	if len(out) > maxRenderScripts {
		out = out[:maxRenderScripts]
	}
	return out
}
