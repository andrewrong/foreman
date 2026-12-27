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

// replayNarrowing limits a replay run to a commit's added tests (D-640).
type replayNarrowing struct {
	tests, files []string // the added covers tests and the commit's test files
	narrowed     bool     // a command was narrowed
}

// apply narrows steps in place and logs what was done; nil does nothing.
func (n *replayNarrowing) apply(steps []l0Step, log io.Writer) {
	if n == nil {
		return
	}
	for i, st := range steps {
		if st.setup() {
			continue
		}
		argv := n.goTest(st.dir, st.argv)
		if argv == nil {
			argv = n.pytest(st.argv)
		}
		if argv != nil {
			steps[i].argv, n.narrowed = argv, true
		}
	}
	line := "full L0: no test command that can be narrowed"
	switch {
	case n.narrowed:
		line = "narrowed to the added tests " + strings.Join(n.tests, ", ")
	case n.tests == nil:
		line = "full L0: the narrowed run did not prove the verdict"
	}
	fmt.Fprintf(log, "# red-green replay: %s\n", line)
}

// goTest is "go test" running only the added tests (in only their packages,
// if the command covers those and no other test code changed), or nil.
func (n *replayNarrowing) goTest(dir string, argv []string) []string {
	at := slices.Index(argv, "test")
	if at < 1 || filepath.Base(argv[at-1]) != "go" ||
		!n.has(".go") || slices.ContainsFunc(argv, func(a string) bool { return strings.HasPrefix(a, "-run") || a == "-args" }) {
		return nil
	}
	first := len(argv) // the trailing package arguments
	for first > at+1 && (argv[first-1] == "." || strings.HasPrefix(argv[first-1], "./")) {
		first--
	}
	given, pkgs := argv[first:], []string(nil)
	for _, f := range n.files {
		rel, under := strings.CutPrefix(f, strings.TrimPrefix(dir+"/", "./"))
		if !under || !strings.HasSuffix(f, ".go") {
			continue
		}
		pkg := strings.TrimSuffix("./"+path.Dir(rel), "/.")
		if !strings.HasSuffix(f, "_test.go") || !slices.Contains(given, "./...") && !slices.Contains(given, pkg) {
			pkgs = nil
			break
		}
		pkgs = append(pkgs, pkg)
	}
	if pkgs == nil {
		pkgs = given
	}
	out := append(slices.Clone(argv[:at+1]), "-v", "-run", RunPattern(n.tests)) // -v: the log must show what ran
	return append(append(out, argv[at+1:first]...), pkgs...)
}

// has says whether the commit has a test file with the extension.
func (n *replayNarrowing) has(ext string) bool {
	return slices.ContainsFunc(n.files, func(f string) bool { return strings.HasSuffix(f, ext) })
}

// pytest selects the added tests, every file still collected, or is nil.
func (n *replayNarrowing) pytest(argv []string) []string {
	at := slices.IndexFunc(argv, func(a string) bool { return filepath.Base(a) == "pytest" })
	if at < 0 || at > 0 && !slices.Contains([]string{"-m", "run", "--"}, argv[at-1]) ||
		slices.ContainsFunc(argv[at+1:], func(a string) bool { return a == "--" || strings.HasPrefix(a, "-k") }) ||
		!n.has(".py") {
		return nil
	}
	return append(slices.Clone(argv), "-k", strings.Join(n.tests, " or "), "-rA")
}

// proves: the narrowed run is red for the right reason, green with every added
// test seen running, or infra. Anything else needs the full L0.
func (n *replayNarrowing) proves(res model.Event, out string) bool {
	switch res.Name {
	case model.EventCheckPass:
		ran := model.RanGoTests(out)
		return !slices.ContainsFunc(n.tests, func(t string) bool {
			return !ran[t] && !regexp.MustCompile(`(?m)::`+regexp.QuoteMeta(t)+`(\[|\s|$)`).MatchString(out)
		})
	case model.EventCheckFail:
		return redAtCommit(res, n.tests) || missingProdCode(lastCommandOutput(res.LogTail), n.files)
	}
	return true
}
