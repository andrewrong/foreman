package policy

import (
	"os"
	"slices"
	"strings"
	"testing"
)

// D-085: the toolchain directories lead PATH and join allowRead; the inputs
// they were applied to are not modified.
func TestPolicyWithToolchain(t *testing.T) {
	fx := newFixture(t)
	tool := fx.p("tc/go")
	orig := fx.in
	p := mustNew(t, orig.WithToolchain([]string{tool}, []string{tool}))
	// Only the lead is fixed: the rest is realpath'd (/bin is /usr/bin on some Linux systems).
	if !slices.ContainsFunc(p.Env(), func(kv string) bool { return strings.HasPrefix(kv, "PATH="+tool+":") }) {
		t.Errorf("PATH not led by the toolchain: %v", p.Env())
	}
	if !slices.Contains(p.AllowReadPaths(), tool) {
		t.Errorf("allowRead lacks the toolchain: %v", p.AllowReadPaths())
	}
	if orig.Path != "/usr/bin:/bin" || len(orig.ReadPaths) != 1 {
		t.Errorf("WithToolchain modified its receiver: %+v", orig)
	}
}

// The mirror's config and refs are not readable: only objects/ is allowRead.
func TestPolicyMirrorReadIsObjectsOnly(t *testing.T) {
	fx := newFixture(t)
	for _, p := range mustNew(t, fx.in).AllowReadPaths() {
		if p == fx.p("m/repo.git") {
			t.Errorf("the whole mirror is allowRead: %s", p)
		}
	}
}

// D-532: PATH is the project toolchain dirs, then NodeDir, then the base PATH;
// NodeDir is resolved like every PATH entry and must be absolute.
func TestPolicyPathOrdersToolchainNodeDirBase(t *testing.T) {
	fx := newFixture(t)
	tool, node := fx.p("tc/go"), fx.p("tc")
	// A merged-usr base PATH like a Linux runner's /usr/bin:/bin, where /bin is a
	// symlink to usr/bin: policy.New resolves every PATH entry (D-085), so the
	// base comes out as the real dir twice. Built under the fixture so the test
	// does not depend on the host's /bin layout.
	usrBin := fx.p("usr/bin")
	if err := os.MkdirAll(usrBin, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("usr/bin", fx.p("bin")); err != nil {
		t.Fatal(err)
	}
	fx.in.Path = usrBin + ":" + fx.p("bin")
	baseWant := usrBin + ":" + usrBin
	in := fx.in.WithToolchain([]string{tool}, []string{tool})
	path := func(p Policy) string {
		for _, kv := range p.Env() {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				return v
			}
		}
		return ""
	}
	if got := path(mustNew(t, in)); got != tool+":"+baseWant {
		t.Errorf("without NodeDir PATH = %q", got)
	}
	withNode, err := mustNew(t, in).WithNodeDir(node)
	if err != nil {
		t.Fatal(err)
	}
	got := path(withNode)
	if got != tool+":"+node+":"+baseWant {
		t.Errorf("PATH = %q, want toolchain, node dir, base", got)
	}
	if _, err := mustNew(t, in).WithNodeDir("relative/bin"); err == nil {
		t.Error("a relative NodeDir was accepted")
	}
}
