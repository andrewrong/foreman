package onboard

import (
	"context"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

type fakeTree struct {
	heads map[string]string // "default" and branch names -> sha
	files map[string]map[string]string
	asked []string
}

func (f *fakeTree) DefaultHead(context.Context) (string, error) { return f.heads["default"], nil }
func (f *fakeTree) TreeFiles(_ context.Context, sha string) ([]string, error) {
	f.asked = append(f.asked, sha)
	var out []string
	for n := range f.files[sha] {
		out = append(out, n)
	}
	return out, nil
}
func (f *fakeTree) Blob(_ context.Context, sha, path string) (string, error) {
	return f.files[sha][path], nil
}

func tsProbe(tree TreeSource) LangProbe {
	return LangProbe{Tree: tree,
		Profiles:  []model.Profile{{Lang: "typescript", Markers: []string{"package.json"}, Exts: []string{".ts"}, Tools: []string{"node"}}},
		ParseMise: func(string) map[string]bool { return map[string]bool{"node": true} }}
}

// test:onboarding-flags-undeclared-pnpm (D-149, S1): a repository with a
// pnpm-lock.yaml, or a package.json whose packageManager is pnpm, fails S1
// when mise.toml does not declare pnpm; declaring it, or using npm, passes.
func TestOnboardingFlagsUndeclaredPnpm(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files map[string]string
		flag  bool
	}{
		{"lockfile", map[string]string{"package.json": "{}", "a.ts": "", "pnpm-lock.yaml": "", "mise.toml": "x"}, true},
		{"packageManager", map[string]string{"package.json": `{"packageManager": "pnpm@9.1.0"}`, "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}, true},
		{"npm", map[string]string{"package.json": `{"packageManager": "npm@10"}`, "a.ts": "", "mise.toml": "x", "package-lock.json": "{}"}, false},
	} {
		tree := &fakeTree{heads: map[string]string{"default": "d"}, files: map[string]map[string]string{"d": c.files}}
		f, err := tsProbe(tree).Facts(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		r := byID(AdmissionResults(f))["S1"]
		if got := strings.Contains(r.Detail, "pnpm"); got != c.flag || (c.flag && r.Status != ObFail) {
			t.Errorf("%s: S1 %+v, want flagged=%v", c.name, r, c.flag)
		}
		if c.flag {
			f.Mise["pnpm"] = true
			if r := byID(AdmissionResults(f))["S1"]; strings.Contains(r.Detail, "pnpm") {
				t.Errorf("%s: pnpm declared but S1 is %+v", c.name, r)
			}
		}
	}
}

// test:onboarding-detects-languages-on-tracked-branch (D-149, OB-18): a probe
// with Head set reads that commit, not the mirror's default branch.
func TestOnboardingDetectsLanguagesOnTrackedBranch(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{heads: map[string]string{"default": "main-sha"}, files: map[string]map[string]string{
		"main-sha": {"README.md": ""}, "dev-sha": {"package.json": "{}", "a.ts": ""}}}
	p := tsProbe(tree)
	p.Tracking = true
	p.Head = func(context.Context) (string, error) { return "dev-sha", nil }
	f, err := p.Facts(context.Background())
	if err != nil || f.Head != "dev-sha" || len(f.Det.Langs()) != 1 {
		t.Fatalf("facts %+v, err %v: want the tracked branch's typescript", f, err)
	}
}
