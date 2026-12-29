package app

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/testkit"
)

// L0 runs AI-written code, so the check policy keeps integrate/ denyWrite
// (access.yaml layout); the l0 checkout under runs/<id>/ is still accepted.
func TestCheckPolicyKeepsIntegrateDenyWrite(t *testing.T) {
	t.Parallel()
	d := testkit.ShortDir(t, "fmc")
	home, err := filepath.EvalSymlinks(d)
	if err != nil {
		t.Fatal(err)
	}
	integ := filepath.Join(home, "projects/p/integrate")
	warmSrc := filepath.Join(home, "projects/p/warm-integrate") // D-687
	for _, sub := range []string{"db", "logs", "runs-failed", "config", "inbox", "projects/p/repo.git/objects", "projects/p/integrate", "projects/p/warm-integrate", "cache/p", "runs/r1/l0", "windows"} {
		testkit.Mkdir(t, filepath.Join(home, sub))
	}
	mirror := filepath.Join(home, "projects/p/repo.git")
	cfg := Config{Home: home, Project: "p", Path: "/usr/bin"}
	cfg.SessionGit.Name, cfg.SessionGit.Email = "s", "s@users.noreply.example"
	in := sessionPolicy(cfg, integ, mirror, "main")
	if n, _ := in.Machine(); n < 1 {
		t.Fatalf("D-614: sessionPolicy has no real machine reader (ncpu=%d)", n)
	}
	deny := []string{filepath.Join(home, "db"), filepath.Join(home, "logs"), filepath.Join(home, "runs-failed"), filepath.Join(home, "config"), filepath.Join(home, "inbox"), mirror, integ, warmSrc, filepath.Join(home, "windows")}
	if len(in.DenyWrite) != len(deny) {
		t.Fatalf("DenyWrite %v, want %v", in.DenyWrite, deny)
	}
	found := false
	for _, d := range in.DenyWrite {
		found = found || d == integ
	}
	if !found {
		t.Fatalf("integrate/ missing from DenyWrite %v", in.DenyWrite)
	}
	if in.MirrorRepo != mirror || in.SessionGit.DefaultBranch != "main" {
		t.Fatalf("mirror or default branch not wired: %+v", in)
	}
	in.SessionRepo, in.RunTmp = filepath.Join(home, "runs/r1/l0"), filepath.Join(home, "runs/r1")
	if _, err := policy.New(in); err != nil {
		t.Fatalf("policy refuses the l0 working directory: %v", err)
	}
	in.SessionRepo = integ
	if _, err := policy.New(in); err == nil {
		t.Fatal("policy accepts the integration directory as working directory")
	}
	in.SessionRepo = warmSrc
	if _, err := policy.New(in); err == nil {
		t.Fatal("policy accepts the warm-up's directory as working directory")
	}
	// A project skipped at start-up (D-306) and wired before D-687 has no
	// warm-up directory yet; the other projects' sessions must still start.
	testkit.Mkdir(t, filepath.Join(home, "projects/old/repo.git"))
	testkit.Mkdir(t, filepath.Join(home, "projects/old/integrate"))
	cfg.peers = []string{"old"}
	in = sessionPolicy(cfg, integ, mirror, "main")
	in.SessionRepo, in.RunTmp = filepath.Join(home, "runs/r1/l0"), filepath.Join(home, "runs/r1")
	if _, err := policy.New(in); err != nil {
		t.Fatalf("policy with a peer that has no warm-up directory: %v", err)
	}
}

// Window files, and with them every window's private documents, are closed to
// sessions and L0 wherever FOREMAN_HOME is (D-686).
// test:window-private-closed-to-runs (D-686)
func TestWindowPrivateClosedToRuns(t *testing.T) {
	t.Parallel()
	home, err := filepath.EvalSymlinks(testkit.ShortDir(t, "fmw"))
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"db", "logs", "runs-failed", "config", "inbox", "windows/p-req/private", "projects/p/repo.git/objects", "projects/p/integrate", "cache/p", "runs/r1/l0"} {
		testkit.Mkdir(t, filepath.Join(home, sub))
	}
	cfg := Config{Home: home, Project: "p", Path: "/usr/bin"}
	cfg.SessionGit.Name, cfg.SessionGit.Email = "s", "s@users.noreply.example"
	in := sessionPolicy(cfg, filepath.Join(home, "projects/p/integrate"), filepath.Join(home, "projects/p/repo.git"), "main")
	in.SessionRepo, in.RunTmp = filepath.Join(home, "runs/r1/l0"), filepath.Join(home, "runs/r1")
	p, err := policy.New(in)
	if err != nil {
		t.Fatal(err)
	}
	windows := filepath.Join(home, "windows")
	if !slices.Contains(p.DenyReadPaths(), windows) || !slices.Contains(p.DenyWritePaths(), windows) {
		t.Fatalf("windows/ not closed: denyRead %v denyWrite %v", p.DenyReadPaths(), p.DenyWritePaths())
	}
	for _, a := range p.AllowReadPaths() {
		if a == windows || strings.HasPrefix(a, windows+"/") || strings.HasPrefix(windows, a+"/") {
			t.Errorf("allowRead %s opens windows/", a)
		}
	}
}
