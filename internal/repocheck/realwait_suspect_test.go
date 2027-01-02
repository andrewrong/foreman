package repocheck

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestNoRealWaitChecksOnlySuspects runs the check over a module holding every
// way to name a waiting function: only the packages that hold such a name are
// type-checked, and each use is still reported.
func TestNoRealWaitChecksOnlySuspects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	testkit.WriteFiles(t, root, map[string]string{
		"go.mod": "module example.com/s\n\ngo 1.27\n",
		// An aliased import and a production clock read.
		"alias/a.go": "package alias\n\nimport tm \"time\"\n\nvar Start = tm.Now()\n",
		// A dot import and a method value.
		"dot/d.go": "package dot\n\nimport . \"context\"\n\nvar F = WithTimeout\n",
		// Only the test of this package waits.
		"ext/e.go": "package ext\n",
		"ext/e_test.go": "package ext_test\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n" +
			"func TestE(t *testing.T) { <-time.After(1) }\n",
		// Names that cannot be findings: marked lines, a method of the same
		// name, another package's function, a clock read in a test, and a
		// production file of internal/clock.
		"clean/c.go": "package clean\n\nimport \"time\"\n\nfunc C(a, b time.Time) bool {\n" +
			"\ttime.Sleep(1) // real-clock: fixture\n\treturn a.After(b)\n}\n",
		"clean/c_test.go": "package clean\n\nimport (\n\t\"testing\"\n\t\"time\"\n)\n\n" +
			"type fake struct{}\n\nfunc (fake) Sleep() {}\n\nfunc TestC(t *testing.T) {\n" +
			"\t_ = time.Now()\n\tfake{}.Sleep()\n\ttime.Sleep(1) // hang-guard\n}\n",
		"internal/clock/k.go": "package clock\n\nimport \"time\"\n\nfunc Now() time.Time { return time.Now() }\n",
	})

	var dirs []string
	for f := range realWaitSuspects(t, root) {
		dirs = append(dirs, filepath.Base(filepath.Dir(f)))
	}
	slices.Sort(dirs)
	if got := fmt.Sprint(dirs); got != "[alias dot ext]" {
		t.Errorf("suspect files are in %s, want [alias dot ext]", got)
	}
	out := realWaitFindings(t, root)
	want := []string{"a.go:5:", "d.go:5:", "e_test.go:8:"}
	if !slices.EqualFunc(out, want, strings.Contains) {
		t.Fatalf("findings = %v, want one each at %v", out, want)
	}
}
