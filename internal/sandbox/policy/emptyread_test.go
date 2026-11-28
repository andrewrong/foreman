package policy

import (
	"slices"
	"testing"
)

// D-085: the toolchain comes from mise, so ReadPaths may be empty (nil or
// []); the policy is valid and allowRead then holds no toolchain directory.
func TestPolicyAcceptsEmptyReadPaths(t *testing.T) {
	fx := newFixture(t)
	for name, rp := range map[string][]string{"nil": nil, "empty": {}} {
		in := fx.in
		in.ReadPaths, in.HarnessPaths = rp, nil
		pol := mustNew(t, in)
		if slices.Contains(pol.AllowReadPaths(), fx.p("tc/go")) {
			t.Errorf("%s: allowRead still lists the toolchain: %v", name, pol.AllowReadPaths())
		}
	}
}
