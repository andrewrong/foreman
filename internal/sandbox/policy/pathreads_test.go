package policy

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// test:policy-allows-path-dirs-under-owner-home (D-380): a PATH directory under
// the owner home or a deny root is read-allowed; one in the system, or inside a
// secret directory, is not added.
func TestPolicyAllowsPathDirsUnderOwnerHome(t *testing.T) {
	fx := newFixture(t)
	bin := fx.p("h/.local/bin")
	data := fx.p("data/tools")
	secret := fx.p("h/.ssh/bin")
	for _, d := range []string{bin, data, secret} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	in := fx.in
	in.Path = "/usr/bin:/bin:" + bin + ":" + data + ":" + secret
	got := mustNew(t, in).AllowReadPaths()
	for _, want := range []string{bin, data} {
		if !slices.Contains(got, want) {
			t.Errorf("allowRead %v lacks PATH dir %s", got, want)
		}
	}
	for _, no := range []string{"/usr/bin", "/bin", secret} {
		if slices.Contains(got, no) {
			t.Errorf("allowRead %v carries %s", got, no)
		}
	}
	if slices.Contains(got, filepath.Dir(bin)) {
		t.Errorf("allowRead %v widened beyond the PATH dir", got)
	}
}
