package deploytest

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
)

// test:self-deploy-ships-skills (D-522): foreman's own release carries the
// repo's skills/ tree next to bin/, so the foreman-submit skill that
// requirement windows load changes atomically with the binary and a rollback
// takes the old skill back with the old binary.
func TestSelfDeployShipsSkills(t *testing.T) {
	r := New(t)
	s := deploy.Self(r.Home, "acme/foreman", "127.0.0.1:1")                                                          // the built-in declaration, only its build is a stand-in
	s.Build, s.Lifecycle = []string{"sh", "-c", "mkdir -p bin && cp app.sh bin/foreman && chmod +x bin/foreman"}, "" // no drain protocol in this rig
	r.Dep.Probes[s.Name] = func(context.Context) bool { return true }
	t.Cleanup(func() { r.Sup.Stop(s.Name, 0) })
	Git(t, r.Remote, "checkout", "-q", "-b", deploy.SelfRef)
	if err := os.MkdirAll(filepath.Join(r.Remote, "skills", "foreman-submit"), 0o755); err != nil {
		t.Fatal(err)
	}
	release := func(sha string) string {
		return Read(filepath.Join(s.Dir, "releases", sha, "skills", "foreman-submit", "SKILL.md"))
	}

	r.Put("skills/foreman-submit/SKILL.md", "skill v1\n")
	v1 := r.Commit("one")
	if res := r.Deploy(s); res.Result != deploy.ResultOK || res.To != v1 {
		t.Fatalf("first deploy: %+v", res)
	}
	r.Clk.Advance(deploy.Cooldown)
	r.Put("skills/foreman-submit/SKILL.md", "skill v2\n")
	v2 := r.Commit("two")
	if res := r.Deploy(s); res.Result != deploy.ResultOK || res.To != v2 {
		t.Fatalf("second deploy: %+v", res)
	}
	if release(v1) != "skill v1\n" || release(v2) != "skill v2\n" {
		t.Fatalf("release skills: v1 %q, v2 %q", release(v1), release(v2))
	}
	if cur := Read(filepath.Join(s.Dir, "current", "skills", "foreman-submit", "SKILL.md")); cur != "skill v2\n" {
		t.Fatalf("skill through current: %q", cur)
	}
}
