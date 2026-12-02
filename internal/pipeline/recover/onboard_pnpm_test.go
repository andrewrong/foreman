package recover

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
		ParseMise: func(string) map[string]bool { return map[string]bool{"node": true} },
		CacheWarm: func(string) bool { return false }, WarmNotes: func() map[string]string { return nil }}
}

// test:onboarding-flags-undeclared-pnpm (D-149, OB-9): a repository with a
// pnpm-lock.yaml, or a package.json whose packageManager is pnpm, is flagged
// when mise.toml does not declare pnpm; declaring it, or using npm, passes.
func TestOnboardingFlagsUndeclaredPnpm(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		files map[string]string
		flag  bool
	}{
		{"lockfile", map[string]string{"package.json": "{}", "a.ts": "", "pnpm-lock.yaml": "", "mise.toml": "x"}, true},
		{"packageManager", map[string]string{"package.json": `{"packageManager": "pnpm@9.1.0"}`, "a.ts": "", "mise.toml": "x"}, true},
		{"npm", map[string]string{"package.json": `{"packageManager": "npm@10"}`, "a.ts": "", "mise.toml": "x"}, false},
	} {
		tree := &fakeTree{heads: map[string]string{"default": "d"}, files: map[string]map[string]string{"d": c.files}}
		f, err := tsProbe(tree).Facts(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		r := byID(LangResults(f, false))["OB-9"]
		if got := strings.Contains(r.Detail, "pnpm"); got != c.flag || (c.flag && r.Status != ObWarn) {
			t.Errorf("%s: OB-9 %+v, want flagged=%v", c.name, r, c.flag)
		}
		if c.flag {
			f.Mise["pnpm"] = true
			if r := byID(LangResults(f, false))["OB-9"]; r.Status != ObPass {
				t.Errorf("%s: pnpm declared but OB-9 is %+v", c.name, r)
			}
		}
	}
}

// test:onboarding-go-base-is-fresh (D-201, OB-13): when the project health has
// no verdict of the checked head, OB-13 runs the base L0 of go on that head and
// reports that run, not an older record.
func TestOnboardingGoBaseIsFresh(t *testing.T) {
	t.Parallel()
	tree := &fakeTree{heads: map[string]string{"default": "newhead"}, files: map[string]map[string]string{
		"newhead": {"go.mod": "module x\n", "a.go": "package x\n", "mise.toml": "x"}}}
	var ran []string
	p := LangProbe{Tree: tree,
		Profiles:  []model.Profile{{Lang: "go", Markers: []string{"go.mod"}, Exts: []string{".go"}, Tools: []string{"go"}}},
		ParseMise: func(string) map[string]bool { return map[string]bool{"go": true} },
		CacheWarm: func(string) bool { return false }, WarmNotes: func() map[string]string { return nil },
		GoBase: func(sha string) (model.LangBase, bool) { // the health record is of an older head
			return model.LangBase{}, sha == "oldhead"
		},
		Base: func(_ context.Context, sha string, _ model.Profile, _ map[string]bool) (model.LangBase, bool) {
			ran = append(ran, sha)
			return model.LangBase{OK: true, Detail: "在 " + sha + " 通过"}, true
		}}
	f, err := p.Facts(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	r := byID(LangResults(f, false))["OB-13"]
	if len(ran) != 1 || ran[0] != "newhead" || r.Status != ObPass || !strings.Contains(r.Detail, "newhead") {
		t.Errorf("ran %v, OB-13 %+v: want a fresh go run on newhead", ran, r)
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
	f, err := p.Facts(context.Background(), false)
	if err != nil || f.Head != "dev-sha" || len(f.Det.Langs()) != 1 {
		t.Fatalf("facts %+v, err %v: want the tracked branch's typescript", f, err)
	}
}
