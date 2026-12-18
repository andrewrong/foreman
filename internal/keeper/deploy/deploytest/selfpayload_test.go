package deploytest

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/keeper/deploy"
	"github.com/andrewrong/foreman/internal/keeper/services"
)

// foremanStub is the built binary of one commit. `release assemble --src S R`
// is what that commit's foreman does to complete its own release R from the
// checkout S: "new" adds a payload item (extra) that the deploying keeper's
// Self declaration knows nothing about, "old" predates the subcommand (usage,
// exit 2), "broken" fails.
func foremanStub(mode string) string {
	assemble := map[string]string{
		"new":    `mkdir -p "$5/skills" "$5/extra" && cp -R "$4/skills/." "$5/skills/" && echo x > "$5/extra/new-item"`,
		"old":    `exit 2`,
		"broken": `echo cannot assemble >&2; exit 1`,
	}[mode]
	return "#!/bin/sh\ncase \"$1\" in\nversion|config) exit 0 ;;\nrelease) " + assemble + " ;;\n*) exec sleep 3600 ;;\nesac\n"
}

type selfRig struct {
	*Rig
	s *services.Service
}

func newSelfRig(t *testing.T) selfRig {
	r := New(t)
	s := deploy.Self(r.Home, "acme/foreman", "127.0.0.1:1")
	s.Build, s.Lifecycle = []string{"sh", "-c", "mkdir -p bin && cp stub.sh bin/foreman && chmod +x bin/foreman"}, ""
	deploy.SelfHooks(r.Dep, s)
	r.Dep.Probes[s.Name] = func(context.Context) bool { return true }
	t.Cleanup(func() { r.Sup.Stop(s.Name, 0) })
	Git(t, r.Remote, "checkout", "-q", "-b", deploy.SelfRef)
	if err := os.MkdirAll(filepath.Join(r.Remote, "skills", "foreman-submit"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.Put("skills/foreman-submit/SKILL.md", "skill\n")
	return selfRig{r, s}
}

// commit builds the next commit with a binary of the given mode and deploys it.
func (r selfRig) commit(mode string) (string, deploy.Result) {
	r.Put("stub.sh", foremanStub(mode))
	sha := r.Commit(mode)
	r.Clk.Advance(deploy.Cooldown)
	return sha, r.Deploy(r.s)
}

func (r selfRig) files(sha string) []string {
	var out []string
	root := filepath.Join(r.s.Dir, "releases", sha)
	filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if rel, _ := filepath.Rel(root, p); err == nil && !e.IsDir() && rel != ".deployed" {
			out = append(out, rel)
		}
		return nil
	})
	slices.Sort(out)
	return out
}

// test:self-deploy-payload-from-new-binary (D-525): what a release contains is
// defined by the commit being deployed, not by the keeper that deploys it. The
// keeper still runs the previous version, so after it installs the artifacts
// it knows, the new binary assembles the rest of its own release before the
// switch; a binary that predates the subcommand ships just what the keeper knows.
func TestSelfDeployPayloadFromNewBinary(t *testing.T) {
	r := newSelfRig(t)
	want := func(sha string, files ...string) {
		t.Helper()
		if got := r.files(sha); !slices.Equal(got, files) {
			t.Fatalf("release %s holds %v, want %v", sha[:7], got, files)
		}
	}

	v1, res := r.commit("new")
	if res.Result != deploy.ResultOK || res.To != v1 {
		t.Fatalf("new binary: %+v", res)
	}
	want(v1, "bin/foreman", "extra/new-item", "skills/foreman-submit/SKILL.md")

	v2, res := r.commit("old") // a commit that predates the subcommand: nothing is lost that the keeper knows
	if res.Result != deploy.ResultOK || res.To != v2 {
		t.Fatalf("old binary: %+v", res)
	}
	want(v2, "bin/foreman", "skills/foreman-submit/SKILL.md")

	_, res = r.commit("broken") // a payload that cannot be assembled is never switched in
	if res.Result != deploy.ResultFailed || !res.NotSwitched || deploy.CurrentSHA(r.s) != v2 {
		t.Fatalf("broken binary: %+v current %s", res, deploy.CurrentSHA(r.s))
	}
	if n := r.Notices(); !strings.Contains(n, "cannot assemble") {
		t.Fatalf("the owner is not told why: %q", n)
	}
}
