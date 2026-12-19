package schema

import (
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:typescript-profile-runs-bun (D-349): with the shipped typescript
// profile and {pm} = bun, a root's L0 installs from the cache with bun
// (bun has no "exec": its runner is "bun run"), full_on reacts to bun.lock and
// bun.lockb, and the profile gives bun its own dependency cache directory.
func TestTypescriptProfileRunsBun(t *testing.T) {
	t.Parallel()
	ps := realProfiles(t)
	det := model.Detect(ps, []string{"pwa/package.json", "pwa/tsconfig.json", "pwa/src/a.ts"}, "")
	spec := model.L0Spec{Profiles: ps, Roots: det.Roots, Changed: []string{"pwa/src/a.ts"},
		PM:       func(model.Root) string { return "bun" },
		Declared: func(model.Root, string, string) bool { return true }}
	var got []string
	for _, r := range model.PlanL0(spec) {
		for _, c := range r.Cmds {
			got = append(got, strings.Join(c.Argv, " "))
		}
	}
	want := []string{"bun install --frozen-lockfile --offline --backend=copyfile", "bun run tsc --noEmit", "bun run eslint src/a.ts", "bun run vitest related --run src/a.ts"}
	if !slices.Equal(got, want) {
		t.Errorf("bun commands %q, want %q", got, want)
	}
	for _, f := range []string{"pwa/bun.lock", "pwa/bun.lockb"} {
		spec.Changed = []string{f}
		var full []string
		for _, r := range model.PlanL0(spec) {
			for _, c := range r.Cmds {
				full = append(full, strings.Join(c.Argv, " "))
			}
		}
		if !slices.Contains(full, "bun run vitest run") {
			t.Errorf("a changed %s must run the full commands, got %q", f, full)
		}
	}
	ts, _ := model.ProfileByLang(ps, "typescript")
	if model.CacheName(ts.Caches["BUN_INSTALL_CACHE_DIR"]) != "bun" {
		t.Errorf("caches %+v: want BUN_INSTALL_CACHE_DIR for bun", ts.Caches)
	}
}
