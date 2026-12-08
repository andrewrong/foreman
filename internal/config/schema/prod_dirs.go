package schema

import (
	"os"
	"sort"
)

// ProdSecretDirs lists the directories a model session must neither read nor
// write (D-335 PR-11): secrets_dir and every project's dsn_from.dir, each once,
// sorted, existing directories only (the sandbox refuses a missing path).
func ProdSecretDirs(projects map[string]Project, secretsDir string) []string {
	set := map[string]bool{}
	add := func(d string) {
		if d == "" || set[d] {
			return
		}
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			set[d] = true
		}
	}
	add(secretsDir)
	for _, p := range projects {
		for _, db := range p.Databases {
			if db.DSNFrom != nil {
				add(db.DSNFrom.Dir)
			}
		}
	}
	out := make([]string, 0, len(set))
	for d := range set {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}
