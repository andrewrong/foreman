package check

import "github.com/andrewrong/foreman/internal/spec/model"

// Base placeholders of L0 commands (D-167).
const (
	// BasePlaceholder is replaced by the base commit in an L0 argv element.
	BasePlaceholder = model.PlaceholderBase
	// BaseEnv is the environment variable that carries the same commit.
	BaseEnv = "FOREMAN_BASE_SHA"
)

// withBase replaces BasePlaceholder in argv by base. Without a base the
// argv is returned as it is.
func withBase(argv []string, base string) []string {
	if base == "" {
		return argv
	}
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == BasePlaceholder {
			a = base
		}
		out[i] = a
	}
	return out
}

func baseEnv(base string) map[string]string {
	if base == "" {
		return nil
	}
	return map[string]string{BaseEnv: base}
}

// projectWideSteps are the project's own L0 commands ([[ci]] l0), run in the
// checkout root after the language commands on every check, also when no
// language root was touched: CI runs repository-wide checks on every pull
// request (D-167).
func projectWideSteps(j l0Job) []l0Step {
	o, ok := j.Override[model.ProjectWide]
	if !ok || o.L0 == nil {
		return nil
	}
	var out []l0Step
	for _, argv := range *o.L0 {
		out = append(out, l0Step{argv: argv, dir: "."})
	}
	return out
}
