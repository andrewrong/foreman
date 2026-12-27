package check

import (
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// replayNarrowing limits a replay run to a commit's added tests (D-640, D-655).
type replayNarrowing struct {
	tests, files      []string // the added covers tests and the commit's test files
	narrowed, skipped bool     // a test command was narrowed, or left out
}

// apply narrows the test commands, drops those that cannot be narrowed (a
// replay never runs a whole suite) and logs both; nil keeps every step.
func (n *replayNarrowing) apply(steps []l0Step, log io.Writer) []l0Step {
	if n == nil {
		return steps
	}
	var kept []l0Step
	for _, st := range steps {
		if !st.setup() {
			argv := n.goTest(st.dir, st.argv)
			if argv == nil {
				argv = n.pytest(st.argv)
			}
			if argv == nil {
				argv = n.vitest(st.dir, st.argv)
			}
			switch {
			case argv != nil:
				st.argv, n.narrowed = argv, true
			case model.CmdKind(st.argv, false) == model.KindTest:
				n.skipped = true
				fmt.Fprintf(log, "# red-green replay: skipped, no added test to run: %s\n", strings.Join(st.argv, " "))
				continue
			}
		}
		kept = append(kept, st)
	}
	if n.narrowed {
		fmt.Fprintf(log, "# red-green replay: narrowed to the added tests %s\n", strings.Join(n.tests, ", "))
	}
	return kept
}

// goTest is "go test" running only the added tests, in only the packages of the
// commit's test files that the command covers, or nil.
func (n *replayNarrowing) goTest(dir string, argv []string) []string {
	at := slices.Index(argv, "test")
	if at < 1 || filepath.Base(argv[at-1]) != "go" ||
		slices.ContainsFunc(argv, func(a string) bool { return strings.HasPrefix(a, "-run") || a == "-args" }) {
		return nil
	}
	first := len(argv) // the trailing package arguments
	for first > at+1 && (argv[first-1] == "." || strings.HasPrefix(argv[first-1], "./")) {
		first--
	}
	if slices.ContainsFunc(argv[at+1:first], func(a string) bool { return strings.HasSuffix(a, "...") }) {
		return nil // a package pattern this cannot narrow
	}
	given := argv[first:]
	if len(given) == 0 {
		given = []string{"."}
	}
	var pkgs []string
	for _, rel := range n.under(dir, "_test.go") {
		pkg := strings.TrimSuffix("./"+path.Dir(rel), "/.")
		if slices.ContainsFunc(given, func(g string) bool {
			root, all := strings.CutSuffix(g, "/...")
			return g == pkg || all && (pkg == root || strings.HasPrefix(pkg, root+"/"))
		}) {
			pkgs = append(pkgs, pkg)
		}
	}
	if pkgs == nil {
		return nil
	}
	out := append(slices.Clone(argv[:at+1]), "-v", "-run", RunPattern(n.tests)) // -v: the log must show what ran
	return append(append(out, argv[at+1:first]...), pkgs...)
}

// under are the commit's test files below dir with the suffix, relative to it.
func (n *replayNarrowing) under(dir, suffix string) (rels []string) {
	for _, f := range n.files {
		if rel, ok := strings.CutPrefix(f, strings.TrimPrefix(dir+"/", "./")); ok && strings.HasSuffix(f, suffix) {
			rels = append(rels, rel)
		}
	}
	return rels
}

// pytest selects the added tests, every file still collected, or is nil.
func (n *replayNarrowing) pytest(argv []string) []string {
	at := slices.IndexFunc(argv, func(a string) bool { return filepath.Base(a) == "pytest" })
	if at < 0 || at > 0 && !slices.Contains([]string{"-m", "run", "--"}, argv[at-1]) ||
		slices.ContainsFunc(argv[at+1:], func(a string) bool { return a == "--" || strings.HasPrefix(a, "-k") }) ||
		n.under(".", ".py") == nil {
		return nil
	}
	return append(slices.Clone(argv), "-k", strings.Join(n.tests, " or "), "-rA")
}

var (
	jsFile       = regexp.MustCompile(`\.[cm]?[jt]sx?$`)
	noneSelected = regexp.MustCompile(`(?m)^no tests ran$|^=+ \d+ deselected in |No test files found`)
)

// vitest is "vitest run" or "vitest related" over the commit's test files in
// place of the command's file arguments, or nil.
func (n *replayNarrowing) vitest(dir string, argv []string) []string {
	at := slices.IndexFunc(argv, func(a string) bool { return filepath.Base(a) == "vitest" })
	if at < 0 || at+1 == len(argv) || argv[at+1] != "run" && argv[at+1] != "related" {
		return nil
	}
	files := slices.DeleteFunc(n.under(dir, ""), func(f string) bool { return !jsFile.MatchString(f) })
	if len(files) == 0 {
		return nil
	}
	end := len(argv)
	for end > at+2 && !strings.HasPrefix(argv[end-1], "-") && argv[end-2] != "--config" && argv[end-2] != "-c" &&
		(jsFile.MatchString(argv[end-1]) || strings.Contains(argv[end-1], "/")) {
		end--
	}
	return append(slices.Clone(argv[:end]), files...)
}

// unproven says that the run passed, or selected nothing, without showing the
// added tests: it says nothing about them. A command that is no test run is
// judged by its result, and so is vitest, which names no tests in its output.
func (n *replayNarrowing) unproven(res model.Event, out string) bool {
	switch {
	case !n.narrowed && !n.skipped:
		return false
	case res.Name == model.EventCheckFail:
		return noneSelected.MatchString(lastCommandOutput(res.LogTail))
	case res.Name != model.EventCheckPass || n.narrowed && n.under(".", ".go") == nil && n.under(".", ".py") == nil:
		return false
	}
	ran := model.RanGoTests(out)
	return slices.ContainsFunc(n.tests, func(t string) bool {
		return !ran[t] && !regexp.MustCompile(`(?m)::`+regexp.QuoteMeta(t)+`(\[|\s|$)`).MatchString(out)
	})
}
