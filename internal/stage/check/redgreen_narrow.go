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
	unread            bool     // one ran as given: what it selects cannot be read
}

// apply narrows the test commands, drops those with nothing to run and those
// that only lint, and logs both; an unreadable selection runs as given.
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
			why := ""
			switch {
			case model.LintOnly(st.argv):
				why = "lint command" // the final head runs it (D-655 amends D-294)
			case len(argv) > 0:
				st.argv, n.narrowed = argv, true
			case argv != nil:
				why, n.skipped = "no added test to run", true
			case model.CmdKind(st.argv, false) == model.KindTest:
				n.unread = true
			}
			if why != "" {
				fmt.Fprintf(log, "# red-green replay: skipped, %s: %s\n", why, strings.Join(st.argv, " "))
				continue
			}
		}
		kept = append(kept, st)
	}
	if n.narrowed {
		fmt.Fprintf(log, "# red-green replay: narrowed to the added tests %s\n", strings.Join(n.tests, ", "))
	}
	n.skipped = n.skipped || !slices.ContainsFunc(kept, func(st l0Step) bool { return !st.setup() }) // only dropped ones
	return kept
}

// goTest is "go test" running only the added tests, in only the packages of the
// commit's test files that the command covers: empty when there is none, nil when
// the command is no "go test" or its selection cannot be read. pytest and vitest
// answer the same way.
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
		return []string{}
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

// pytest selects the added tests, every file still collected.
func (n *replayNarrowing) pytest(argv []string) []string {
	at := slices.IndexFunc(argv, func(a string) bool { return filepath.Base(a) == "pytest" })
	if at < 0 || at > 0 && !slices.Contains([]string{"-m", "run", "--"}, argv[at-1]) ||
		slices.ContainsFunc(argv[at+1:], func(a string) bool { return a == "--" || strings.HasPrefix(a, "-k") }) {
		return nil
	}
	if n.under(".", ".py") == nil {
		return []string{}
	}
	return append(slices.Clone(argv), "-k", strings.Join(n.tests, " or "), "-rA")
}

var (
	jsFile       = regexp.MustCompile(`\.[cm]?[jt]sx?$`)
	noneSelected = regexp.MustCompile(`(?m)^no tests ran$|^=+ \d+ deselected in |No test files found`)
)

// vitest is "vitest run" or "vitest related" over the commit's test files in
// place of the command's file arguments.
func (n *replayNarrowing) vitest(dir string, argv []string) []string {
	at := slices.IndexFunc(argv, func(a string) bool { return filepath.Base(a) == "vitest" })
	if at < 0 || at+1 == len(argv) || argv[at+1] != "run" && argv[at+1] != "related" {
		return nil
	}
	files := slices.DeleteFunc(n.under(dir, ""), func(f string) bool { return !jsFile.MatchString(f) })
	if len(files) == 0 {
		return []string{}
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
	case n.unread || !n.narrowed && !n.skipped:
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
