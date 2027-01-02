package repocheck

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/testkit"
)

// TestNoRealWaitLoadIsRaceFree runs the check over a module whose packages all
// range over the same instantiated generic types of a dependency (as real ones
// range over strings.SplitSeq's iter.Seq[string]). go/types reads and fills in
// such a type without synchronization, so type-checking the packages
// concurrently over shared imports fails under -race (CI run 53270603890).
func TestNoRealWaitLoadIsRaceFree(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	dep := "package dep\n\ntype Seq[T any] func(func(T) bool)\n\n"
	// Each package waits, so each is type-checked.
	use := "package p\n\nimport (\n\t\"time\"\n\n\t\"example.com/dep\"\n)\n\nfunc W() { time.Sleep(1) }\n\n"
	for i := range 200 {
		dep += fmt.Sprintf("type K%d int\n\nfunc G%d() Seq[K%d] { return nil }\n\n", i, i, i)
		use += fmt.Sprintf("func F%d() (n int) {\n\tfor range dep.G%d() {\n\t\tn++\n\t}\n\treturn n\n}\n\n", i, i)
	}
	// dep is a module of its own, so the check reads it from export data.
	files := map[string]string{
		"go.mod":     "module example.com/race\n\ngo 1.27\n\nrequire example.com/dep v0.0.0\n\nreplace example.com/dep => ./dep\n",
		"dep/go.mod": "module example.com/dep\n\ngo 1.27\n",
		"dep/dep.go": dep,
	}
	for i := range 8 {
		files[fmt.Sprintf("p%d/p.go", i)] = use
	}
	// An external test reaches what only the test variant of p0 exports, so the
	// load must hand it that variant; its one real wait must still be reported.
	// p1 has a test variant: its own wait must be reported once, not twice.
	files["p1/w_test.go"] = "package p\n\nimport \"testing\"\n\nfunc TestW(t *testing.T) { W() }\n"
	files["p0/export_test.go"] = "package p\n\nvar ExportF = F0\n"
	files["p0/x_test.go"] = "package p_test\n\nimport (\n\t\"testing\"\n\t\"time\"\n\n\tp \"example.com/race/p0\"\n)\n\n" +
		"func TestX(t *testing.T) {\n\ttime.Sleep(time.Duration(p.ExportF()))\n}\n"
	testkit.WriteFiles(t, root, files)
	out := realWaitFindings(t, root)
	want := []string{"p0/p.go:9:", "p0/x_test.go:11:"}
	for i := 1; i < 8; i++ {
		want = append(want, fmt.Sprintf("p%d/p.go:9:", i))
	}
	if !slices.EqualFunc(out, want, strings.Contains) {
		t.Fatalf("findings = %v, want one each at %v", out, want)
	}
}
