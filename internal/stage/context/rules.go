package context

import (
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// LanguageRules returns the short rules (rules.md) of the languages whose files
// the step changed (D-020), each once, sorted by language; generated files and
// files of no profiled language select nothing. When no changed file is known
// yet (the first coder Run) it returns the rules of every language the project
// has a root for.
func LanguageRules(ps []model.Profile, roots []model.Root, changed []string) []string {
	langs := map[string]bool{}
	for _, f := range changed {
		if o, ok := model.Owner(ps, roots, nil, f); ok {
			langs[o.Lang] = true
		}
	}
	if len(changed) == 0 {
		for _, r := range roots {
			langs[r.Lang] = true
		}
	}
	var names []string
	for l := range langs {
		names = append(names, l)
	}
	sort.Strings(names)
	var out []string
	for _, l := range names {
		if p, ok := model.ProfileByLang(ps, l); ok && strings.TrimSpace(p.Rules) != "" {
			out = append(out, strings.TrimSpace(p.Rules))
		}
	}
	return out
}
