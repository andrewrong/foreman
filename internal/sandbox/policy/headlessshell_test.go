package policy

import (
	"path/filepath"
	"slices"
	"testing"
)

// test:session-policy-reads-headless-shell (D-524): the directory of a
// configured headless shell is readable by the session (srt allowRead); unset
// adds nothing, and a relative path is refused.
func TestSessionPolicyReadsHeadlessShell(t *testing.T) {
	f := newFixture(t)
	in := f.in
	in.HeadlessShell = f.p("tc/go/chrome-headless-shell")
	if got := mustNew(t, in).AllowReadPaths(); !slices.Contains(got, filepath.Dir(in.HeadlessShell)) {
		t.Errorf("allowRead %v lacks the headless shell directory", got)
	}
	in.HeadlessShell = ""
	if got := mustNew(t, in).AllowReadPaths(); slices.Contains(got, f.p("tc/go/chrome-headless-shell")) || slices.Contains(got, ".") {
		t.Errorf("unset shell added a read path: %v", got)
	}
	in.HeadlessShell = "chrome-headless-shell"
	if _, err := New(in); err == nil {
		t.Error("a relative headless shell path was accepted")
	}
}
