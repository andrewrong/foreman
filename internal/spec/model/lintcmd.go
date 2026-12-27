package model

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// PlaceholderBase in a check command is the commit the change is compared with.
const PlaceholderBase = "{base_sha}"

// LinterAt finds the linter command in argv: the index right after the tool's
// subcommand (where flags may be inserted) and the tool's name; ok is false
// when argv is not a golangci-lint run or go-arch-lint check. The tool may sit
// behind a launcher ("go tool golangci-lint run", "mise exec -- ...").
func LinterAt(argv []string) (after int, tool string, ok bool) {
	for i, a := range argv {
		name := filepath.Base(a)
		var subs []string
		switch name {
		case "golangci-lint":
			subs = []string{"run"}
		case "go-arch-lint":
			subs = []string{"check", "c"}
		default:
			continue
		}
		if i+1 < len(argv) && slices.Contains(subs, argv[i+1]) {
			return i + 2, name, true
		}
	}
	return 0, "", false
}

// LintWarmCommands are the golangci-lint run commands among l0 and every
// override of it, made to fill the linter's cache from the default branch
// (D-656): the whole tree, and no failure on findings. A command wrapped in a
// shell is not recognised and only means a cold lint.
func LintWarmCommands(l0 [][]string, override map[string]ProfileOverride) [][]string {
	all := slices.Clone(l0)
	for _, name := range slices.Sorted(maps.Keys(override)) {
		for _, c := range []*[][]string{override[name].L0, override[name].Full} {
			if c != nil {
				all = append(all, *c...)
			}
		}
	}
	sub := strings.NewReplacer(PlaceholderBase, "HEAD", PlaceholderGoPackages, "./...")
	var out [][]string
	for _, argv := range all {
		at, tool, ok := LinterAt(argv)
		if !ok || tool != "golangci-lint" {
			continue
		}
		c := slices.Insert(slices.Clone(argv), at, "--allow-serial-runners", "--issues-exit-code=0")
		for i := range c {
			c[i] = sub.Replace(c[i])
		}
		if !slices.ContainsFunc(out, func(o []string) bool { return slices.Equal(o, c) }) {
			out = append(out, c)
		}
	}
	return out
}
