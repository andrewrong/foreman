package recover

import (
	"context"
	"strings"
	"testing"
)

// test:onboarding-fails-unsupported-package-manager (D-322, D-349, OB-12): a
// typescript project whose lockfile or packageManager is not npm, pnpm, yarn or
// bun (deno.lock, a deno packageManager) has a dependency prepare that cannot
// install it; OB-12 reports a failure naming the manager and the file, not a
// silent skip. Supported managers pass.
func TestOnboardingFailsUnsupportedPackageManager(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files map[string]string
		want  string // "" : not flagged
	}{
		{"deno lockfile", map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "deno.lock": ""}, "deno.lock"},
		{"packageManager deno", map[string]string{"package.json": `{"packageManager": "deno@2.0.0"}`, "a.ts": "", "mise.toml": "x"}, "deno"},
		{"bun lockfile", map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "bun.lockb": ""}, ""},
		{"bun text lockfile", map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "bun.lock": ""}, ""},
		{"packageManager bun", map[string]string{"package.json": `{"packageManager": "bun@1.1.0"}`, "a.ts": "", "mise.toml": "x"}, ""},
		{"npm lockfile", map[string]string{"package.json": "{}", "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}, ""},
		{"yarn", map[string]string{"package.json": `{"packageManager": "yarn@4.0.0"}`, "a.ts": "", "mise.toml": "x", "yarn.lock": ""}, ""},
	} {
		tree := &fakeTree{heads: map[string]string{"default": "d"}, files: map[string]map[string]string{"d": c.files}}
		f, err := tsProbe(tree).Facts(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		r := byID(LangResults(f, false))["OB-12"]
		if c.want == "" {
			if r.Status == ObFail {
				t.Errorf("%s: OB-12 %+v, want no failure", c.name, r)
			}
			continue
		}
		if r.Status != ObFail || !strings.Contains(r.Detail, c.want) || !strings.Contains(r.Detail, "不支持") {
			t.Errorf("%s: OB-12 %+v, want fail naming %q", c.name, r, c.want)
		}
	}
}
