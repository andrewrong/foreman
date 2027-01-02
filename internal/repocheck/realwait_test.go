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
	"strconv"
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

// clockUse names what the function name of the package path does to the clock, or
// "" when using it is allowed in test (test support) or production code.
func clockUse(path, name string, test bool) string {
	if slices.Contains(realWaitFuncs()[path], name) {
		return "waits on"
	}
	if !test && path == "time" && name == "Now" {
		return "reads"
	}
	return ""
}

// realWaitKind is clockUse of fn. Methods (time.Time.After) are not the package
// functions.
func realWaitKind(fn *types.Func, test bool) string {
	if fn.Pkg() == nil || fn.Type().(*types.Signature).Recv() != nil {
		return ""
	}
	return clockUse(fn.Pkg().Path(), fn.Name(), test)
}

// realWaitRules says how f of the package pkgPath is checked: whether under the
// rules for test support, and the marker and marked lines that allow a use.
// checked is false for the production files of internal/clock.
func realWaitRules(fset *token.FileSet, f *ast.File, pkgPath string) (test bool, marker string, marked map[int]bool, checked bool) {
	test = isTestSupport(fset, f)
	marker = realClockMarker
	if test {
		marker = hangGuardMarker
	} else if pkgPath == "internal/clock" || strings.HasSuffix(pkgPath, "/internal/clock") {
		return test, marker, nil, false
	}
	return test, marker, markedLines(fset, f, marker), true
}

func runRealWait(pass *analysis.Pass) (any, error) {
	for _, f := range pass.Files {
		test, marker, marked, checked := realWaitRules(pass.Fset, f, pass.Pkg.Path())
		if !checked {
			continue
		}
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

// mayWait reports whether f can hold a finding. A waiting function is reached
// only through an import of its package: as a qualified name, or by its bare name
// after a dot import. It goes by syntax alone, so the type check still decides.
func mayWait(fset *token.FileSet, f *ast.File, pkgPath string) bool {
	test, _, marked, checked := realWaitRules(fset, f, pkgPath)
	if !checked {
		return false
	}
	found := false
	for _, imp := range f.Imports {
		path, err := strconv.Unquote(imp.Path.Value)
		if err != nil || realWaitFuncs()[path] == nil {
			continue
		}
		local := path
		if imp.Name != nil {
			local = imp.Name.Name
		}
		ast.Inspect(f, func(n ast.Node) bool {
			var id *ast.Ident
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if x, ok := n.X.(*ast.Ident); ok && x.Name == local {
					id = n.Sel
				}
			case *ast.Ident:
				if local == "." {
					id = n
				}
			}
			if id != nil && clockUse(path, id.Name, test) != "" && !marked[fset.Position(id.Pos()).Line] {
				found = true
			}
			return !found
		})
	}
	return found
}

// loadModule loads the packages matching patterns in root, their tests included.
func loadModule(t *testing.T, root string, mode packages.LoadMode, patterns ...string) []*packages.Package {
	t.Helper()
	cfg := &packages.Config{
		Mode: mode | packages.NeedName | packages.NeedFiles | packages.NeedCompiledGoFiles | packages.NeedImports |
			packages.NeedDeps,
		Dir:   root,
		Tests: true,
	}
	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		t.Fatal(err)
	}
	for _, pkg := range pkgs {
		if len(pkg.Errors) > 0 {
			t.Fatalf("%s: %v", pkg.ID, pkg.Errors[0])
		}
	}
	return pkgs
}

// realWaitSuspects parses every file of the module, tests included, and returns
// those that may wait.
func realWaitSuspects(t *testing.T, root string) map[string]bool {
	t.Helper()
	suspects, seen := map[string]bool{}, map[string]bool{}
	fset := token.NewFileSet()
	for _, pkg := range loadModule(t, root, 0, "./...") {
		for _, name := range pkg.GoFiles {
			// A generated test main is outside the module and imports no clock.
			if seen[name] {
				continue
			}
			seen[name] = true
			f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
			if err != nil {
				t.Fatal(err)
			}
			if mayWait(fset, f, pkg.PkgPath) {
				suspects[name] = true
			}
		}
	}
	return suspects
}

// realWaitFindings runs the analyzer over every file of the module that may wait,
// tests included. Only their packages are compiled to export data and
// type-checked: doing so for the whole module took over a minute on CI.
func realWaitFindings(t *testing.T, root string) []string {
	t.Helper()
	suspects := realWaitSuspects(t, root)
	if len(suspects) == 0 {
		return nil
	}
	var dirs []string
	for name := range suspects {
		dirs = append(dirs, filepath.Dir(name))
	}
	slices.Sort(dirs)
	pkgs := covering(loadModule(t, root, packages.NeedExportFile, slices.Compact(dirs)...))
	pkgs = slices.DeleteFunc(pkgs, func(pkg *packages.Package) bool {
		return !slices.ContainsFunc(pkg.GoFiles, func(f string) bool { return suspects[f] })
	})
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
