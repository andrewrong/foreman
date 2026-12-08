package recover

import (
	"context"
	"strings"
	"testing"
)

// pairfobTree is the layout that foreman config check rejected before D-349:
// three typescript roots, each with a text bun.lock, and a mise.toml.
func pairfobTree() map[string]string {
	files := map[string]string{"mise.toml": "[tools]\nnode = \"22\"\n"}
	for _, d := range pairfobRoots() {
		files[d+"/package.json"] = "{}"
		files[d+"/tsconfig.json"] = "{}"
		files[d+"/src/a.ts"] = ""
		files[d+"/bun.lock"] = ""
	}
	return files
}

func pairfobRoots() []string { return []string{"pwa", "site/doc", "workers/pairfob-origin"} }

func s1For(t *testing.T, files map[string]string, mise ...string) ObResult {
	t.Helper()
	tree := &fakeTree{heads: map[string]string{"default": "d"}, files: map[string]map[string]string{"d": files}}
	p := tsProbe(tree)
	declared := map[string]bool{"node": true}
	for _, m := range mise {
		declared[m] = true
	}
	p.ParseMise = func(string) map[string]bool { return declared }
	p.Profiles[0].RequireAlso = []string{"tsconfig.json"}
	f, err := p.Facts(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.Det.RootsOf("typescript")) != 3 {
		t.Fatalf("roots %+v, want the three typescript roots", f.Det.Roots)
	}
	for _, r := range AdmissionResults(f) {
		if r.ID == "S1" {
			return r
		}
	}
	t.Fatal("no S1 result")
	return ObResult{}
}

// test:onboarding-accepts-bun (D-349, S1, OB-9): bun.lock or bun.lockb is the
// lockfile of a typescript root and bun is a supported package manager when
// mise.toml declares bun; without the declaration S1 fails naming bun; a root
// with no lockfile at all still fails and names bun.lock among the accepted
// files.
func TestOnboardingAcceptsBun(t *testing.T) {
	t.Parallel()
	if r := s1For(t, pairfobTree(), "bun"); r.Status != ObPass {
		t.Errorf("bun.lock with bun declared: S1 %+v, want pass", r)
	}
	if r := s1For(t, pairfobTree()); r.Status != ObFail || !strings.Contains(r.Detail, "bun") || strings.Contains(r.Detail, "不支持") {
		t.Errorf("bun.lock without bun in mise.toml: S1 %+v, want a fail that asks to declare bun", r)
	}
	bin := pairfobTree()
	for _, d := range pairfobRoots() {
		delete(bin, d+"/bun.lock")
		bin[d+"/bun.lockb"] = ""
	}
	if r := s1For(t, bin, "bun"); r.Status != ObPass {
		t.Errorf("bun.lockb: S1 %+v, want pass", r)
	}
	delete(bin, "pwa/bun.lockb")
	r := s1For(t, bin, "bun")
	if r.Status != ObFail || !strings.Contains(r.Detail, "typescript(pwa) 缺") || !strings.Contains(r.Detail, "bun.lock") {
		t.Errorf("root without lockfile: S1 %+v, want a missing-lockfile fail listing bun.lock", r)
	}
}
