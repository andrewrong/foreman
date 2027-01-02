package repocheck

import (
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/analysistest"
	"golang.org/x/tools/go/packages"
)

// Real-time waits (D-268). A test may simulate a timeout through internal/clock
// but never actually wait for one, and production code reaches the wall clock
// only through internal/clock, so the fake clock controls every wait a test can
// reach. The analyzer is type-checked: it resolves every identifier to its
// *types.Func, so renamed and dot imports, aliases and method values
// (f := time.After) are caught as well as direct calls.

const (
	hangGuardMarker = "// hang-guard"
	realClockMarker = "// real-clock:"
)

// realWaitFuncs are the functions that wait on the wall clock, by package path.
func realWaitFuncs() map[string][]string {
	return map[string][]string{
		"time":    {"Sleep", "After", "AfterFunc", "NewTimer", "Tick", "NewTicker"},
		"context": {"WithTimeout", "WithDeadline", "WithTimeoutCause", "WithDeadlineCause"},
	}
}

// markedLines returns the lines of f whose comments start with marker.
func markedLines(fset *token.FileSet, f *ast.File, marker string) map[int]bool {
	lines := map[int]bool{}
	for _, cg := range f.Comments {
		for _, c := range cg.List {
			if strings.HasPrefix(c.Text, marker) {
				lines[fset.Position(c.Pos()).Line] = true
			}
		}
	}
	return lines
}

// isTestSupport reports whether f is a _test.go file or a test kit (a file that
// imports "testing").
func isTestSupport(fset *token.FileSet, f *ast.File) bool {
	if strings.HasSuffix(fset.File(f.Pos()).Name(), "_test.go") {
		return true
	}
	for _, imp := range f.Imports {
		if imp.Path.Value == `"testing"` {
			return true
		}
	}
	return false
}

// realWaitKind names what fn does to the clock, or "" when it is not a real-clock
// call under the rules for test (test support) or production code. Methods
// (time.Time.After) are not the package functions.
func realWaitKind(fn *types.Func, test bool) string {
	if fn.Pkg() == nil || fn.Type().(*types.Signature).Recv() != nil {
		return ""
	}
	for _, name := range realWaitFuncs()[fn.Pkg().Path()] {
		if fn.Name() == name {
			return "waits on"
		}
	}
	if !test && fn.Pkg().Path() == "time" && fn.Name() == "Now" {
		return "reads"
	}
	return ""
}

func runRealWait(pass *analysis.Pass) (any, error) {
	clockPkg := pass.Pkg.Path() == "internal/clock" || strings.HasSuffix(pass.Pkg.Path(), "/internal/clock")
	for _, f := range pass.Files {
		test := isTestSupport(pass.Fset, f)
		if clockPkg && !test {
			continue
		}
		marker := realClockMarker
		if test {
			marker = hangGuardMarker
		}
		marked := markedLines(pass.Fset, f, marker)
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			fn, ok := pass.TypesInfo.Uses[id].(*types.Func)
			if !ok {
				return true
			}
			if kind := realWaitKind(fn, test); kind != "" && !marked[pass.Fset.Position(id.Pos()).Line] {
				pass.Reportf(id.Pos(), "%s.%s %s the real clock; use internal/clock (or mark the line %q)", fn.Pkg().Name(), fn.Name(), kind, marker)
			}
			return true
		})
	}
	return nil, nil
}

func realWaitAnalyzer() *analysis.Analyzer {
	return &analysis.Analyzer{
		Name: "realwait",
		Doc:  "no real-clock waits in tests, and no real-clock access outside internal/clock (D-268)",
		Run:  runRealWait,
	}
}

func TestNoRealWaitAnalyzer(t *testing.T) {
	t.Parallel()
	dir, err := filepath.Abs("testdata")
	if err != nil {
		t.Fatal(err)
	}
	analysistest.Run(t, dir, realWaitAnalyzer(), "waits", "kit", "internal/clock")
}

// checkedPackage is one package of the module with its type information.
type checkedPackage struct {
	fset  *token.FileSet
	files []*ast.File
	types *types.Package
	info  *types.Info
}

// checkAlone type-checks pkg from source against the export data of its imports,
// read by an importer of its own. packages.Load with NeedTypes checks packages
// concurrently over shared imported types, and go/types fills in an instantiated
// type (iter.Seq[string]) while another checker reads it, which -race reports.
func checkAlone(pkg *packages.Package) (checkedPackage, error) {
	c := checkedPackage{fset: token.NewFileSet(), info: &types.Info{
		Types: map[ast.Expr]types.TypeAndValue{}, Defs: map[*ast.Ident]types.Object{},
		Uses: map[*ast.Ident]types.Object{}, Implicits: map[ast.Node]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{}, Scopes: map[ast.Node]*types.Scope{},
		Instances: map[*ast.Ident]types.Instance{}, FileVersions: map[*ast.File]string{},
	}}
	for _, name := range pkg.CompiledGoFiles {
		f, err := parser.ParseFile(c.fset, name, nil, parser.ParseComments)
		if err != nil {
			return c, err
		}
		c.files = append(c.files, f)
	}
	conf := types.Config{Importer: importer.ForCompiler(c.fset, "gc", func(path string) (io.ReadCloser, error) {
		dep, ok := pkg.Imports[path] // in a test variant, the variant's export
		if !ok {
			return nil, fmt.Errorf("%s does not import %s", pkg.ID, path)
		}
		return os.Open(dep.ExportFile)
	})}
	var err error
	c.types, err = conf.Check(pkg.PkgPath, c.fset, c.files, c.info)
	return c, err
}

// covering returns pkgs without those whose files are all in another one: a
// package beside its test variant, which holds the same files and more. The
// generated test mains hold nothing of the module and are left out too.
func covering(pkgs []*packages.Package) []*packages.Package {
	sort.SliceStable(pkgs, func(i, j int) bool { return len(pkgs[i].CompiledGoFiles) > len(pkgs[j].CompiledGoFiles) })
	have := map[string]bool{}
	var out []*packages.Package
	for _, pkg := range pkgs {
		missing := func(f string) bool { return !have[f] }
		if strings.HasSuffix(pkg.ID, ".test") || !slices.ContainsFunc(pkg.CompiledGoFiles, missing) {
			continue
		}
		for _, f := range pkg.CompiledGoFiles {
			have[f] = true
		}
		out = append(out, pkg)
	}
	return out
}

// realWaitFindings type-checks every file of the module, tests included, and
// runs the analyzer over it.
func realWaitFindings(t *testing.T, root string) []string {
	t.Helper()
	cfg := &packages.Config{
		Mode: packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedDeps | packages.NeedExportFile,
		Dir:   root,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, "./...")
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			t.Fatalf("%s: %v", pkg.ID, pkg.Errors[0])
		}
	}
	pkgs = covering(pkgs)
	checked := make([]checkedPackage, len(pkgs))
	errs := make([]error, len(pkgs))
	var wg sync.WaitGroup
	slots := make(chan struct{}, runtime.GOMAXPROCS(0))
	for i, pkg := range pkgs {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			checked[i], errs[i] = checkAlone(pkg)
		})
	}
	wg.Wait()
	var out []string
	for i, c := range checked {
		if errs[i] != nil {
			t.Fatalf("%s: %v", pkgs[i].ID, errs[i])
		}
		pass := &analysis.Pass{
			Analyzer: realWaitAnalyzer(), Fset: c.fset, Files: c.files, Pkg: c.types, TypesInfo: c.info,
			Report: func(d analysis.Diagnostic) {
				out = append(out, fmt.Sprintf("%s: %s", c.fset.Position(d.Pos), d.Message))
			},
		}
		if _, err := pass.Analyzer.Run(pass); err != nil {
			t.Fatal(err)
		}
	}
	sort.Strings(out)
	return out
}

// TestNoRealWait is check:no-real-wait (D-268).
func TestNoRealWait(t *testing.T) {
	t.Parallel()
	for _, s := range realWaitFindings(t, repoRoot(t)) {
		t.Error(s)
	}
}
