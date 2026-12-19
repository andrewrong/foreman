package toolver

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// Diff is one tool a project declares at a version other than the table's.
type Diff struct {
	Tool string // the table's name
	Key  string // the key as mise.toml writes it (nodejs, npm:pnpm, ...)
	Have string // the declared version; the first that differs when several
	Want string // the table's version
}

// safeKey are the keys the acceptance command can quote; others are left alone.
var safeKey = regexp.MustCompile(`^[A-Za-z0-9_.:/@-]+$`)

// miseTool maps a [tools] key to the table's tool name: a backend prefix
// (aqua:, npm:, ...) and an owner path are dropped, golang and nodejs are
// aliases. Whether the table holds the tool is for the caller to decide.
func miseTool(key string) string {
	k := strings.ToLower(key)
	if i := strings.LastIndex(k, ":"); i >= 0 {
		k = k[i+1:]
	}
	if i := strings.LastIndex(k, "/"); i >= 0 {
		k = k[i+1:]
	}
	switch k {
	case "golang":
		return "go"
	case "nodejs":
		return "node"
	}
	return k
}

// declared are the versions a [tools] value pins: a string, a list of strings,
// or a table with a version.
func declared(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, declared(e)...)
		}
		return out
	case map[string]any:
		return declared(x["version"])
	}
	return nil
}

// Compare lists, in the order of Tools(), the tools mise declares at a version
// other than table's. Only declared tools are compared (a tool the project does
// not declare is never added), the comparison is exact (a prefix such as 1.26 or
// latest differs), and a tool with no table version is skipped.
func Compare(mise []byte, table map[string]string) ([]Diff, error) {
	var doc struct {
		Tools map[string]any `toml:"tools"`
	}
	if _, err := toml.Decode(string(mise), &doc); err != nil {
		return nil, fmt.Errorf("toolver: mise.toml: %w", err)
	}
	var out []Diff
	for key, val := range doc.Tools {
		tool := miseTool(key)
		want := table[tool]
		if want == "" || !slices.Contains(Tools(), tool) || !safeKey.MatchString(key) {
			continue
		}
		for _, have := range declared(val) {
			if have != want {
				out = append(out, Diff{Tool: tool, Key: key, Have: have, Want: want})
				break
			}
		}
	}
	slices.SortFunc(out, func(a, b Diff) int {
		if c := slices.Index(Tools(), a.Tool) - slices.Index(Tools(), b.Tool); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	return out, nil
}

// Target is the identity of a set of differences: tool=version of what the
// table wants, sorted by tool.
func Target(diffs []Diff) string {
	parts := make([]string, 0, len(diffs))
	for _, d := range diffs {
		parts = append(parts, d.Tool+"="+d.Want)
	}
	slices.Sort(parts)
	return strings.Join(slices.Compact(parts), ",")
}
