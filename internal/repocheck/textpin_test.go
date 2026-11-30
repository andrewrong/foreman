package repocheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"path"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// textPinExempt lists the packages whose job is reading spec/ and AGENTS.md.
func textPinExempt(rel string) bool {
	dir := path.Dir(rel)
	return dir == "internal/repocheck" || dir == "internal/spec" || strings.HasPrefix(dir, "internal/spec/")
}

// protectedPath reports whether a string literal names prompts/, spec/ or AGENTS.md.
func protectedPath(s string) bool {
	for _, seg := range strings.Split(s, "/") {
		if seg == "prompts" || seg == "spec" || seg == "AGENTS.md" {
			return true
		}
	}
	return false
}

// readFuncs are the calls that read file content or directory listings.
func readFuncs() map[string]map[string]bool {
	return map[string]map[string]bool{
		"os":            {"ReadFile": true, "Open": true, "ReadDir": true, "DirFS": true},
		"io/ioutil":     {"ReadFile": true, "ReadDir": true},
		"io/fs":         {"ReadFile": true, "ReadDir": true, "Glob": true},
		"path/filepath": {"Glob": true},
	}
}

// compareFuncs are the calls that compare or search text.
func compareFuncs() map[string]map[string]bool {
	return map[string]map[string]bool{
		"strings": {"Contains": true, "ContainsAny": true, "HasPrefix": true, "HasSuffix": true, "Equal": true, "EqualFold": true, "Count": true, "Index": true},
		"bytes":   {"Contains": true, "HasPrefix": true, "HasSuffix": true, "Equal": true, "Count": true, "Index": true},
		"regexp":  {"MatchString": true, "Match": true},
	}
}

func callsAny(n ast.Node, f *ast.File, table map[string]map[string]bool) (*ast.CallExpr, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return nil, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return nil, false
	}
	for pkg, fns := range table {
		if name, ok := importName(f, pkg); ok && name != "." {
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == name && fns[sel.Sel.Name] {
				return call, true
			}
		}
	}
	// method calls on a compiled regexp: re.MatchString(text), re.FindString(text)
	if _, ok := importName(f, "regexp"); ok && table["regexp"] != nil {
		switch sel.Sel.Name {
		case "MatchString", "FindString", "FindAllString", "FindStringSubmatch", "FindAllStringSubmatch":
			return call, true
		}
	}
	return nil, false
}

// isTextDerivation matches string(x), []byte(x) and strings.*/bytes.* calls, which
// keep the text; other calls (a generator, a parser) produce something else.
func isTextDerivation(e ast.Expr) bool {
	call, ok := e.(*ast.CallExpr)
	if !ok {
		return false
	}
	switch fun := call.Fun.(type) {
	case *ast.Ident:
		return fun.Name == "string"
	case *ast.ArrayType:
		return true
	case *ast.SelectorExpr:
		id, ok := fun.X.(*ast.Ident)
		return ok && (id.Name == "strings" || id.Name == "bytes")
	}
	return false
}

func protectedLiteralIn(args []ast.Expr) bool {
	found := false
	for _, a := range args {
		ast.Inspect(a, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && protectedPath(s) {
					found = true
				}
			}
			return true
		})
	}
	return found
}

// isTextCompare matches a comparison against a non-empty string literal.
func isTextCompare(b *ast.BinaryExpr) bool {
	if b.Op != token.EQL && b.Op != token.NEQ {
		return false
	}
	for _, e := range []ast.Expr{b.X, b.Y} {
		if lit, ok := e.(*ast.BasicLit); ok && lit.Kind == token.STRING && lit.Value != `""` && lit.Value != "``" {
			return true
		}
	}
	return false
}

// constLiterals maps "dir:name" to the literal value of every package-level
// const declared with a single literal, over all files in root.
func constLiterals(root string) (map[string]string, error) {
	out := map[string]string{}
	err := eachGoFile(root, anyGoFile, func(rel string, _ *token.FileSet, f *ast.File) {
		for _, d := range f.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			for _, sp := range gd.Specs {
				vs := sp.(*ast.ValueSpec)
				if len(vs.Names) == 1 && len(vs.Values) == 1 {
					if lit, ok := vs.Values[0].(*ast.BasicLit); ok {
						out[path.Dir(rel)+":"+vs.Names[0].Name] = lit.Value
					}
				}
			}
		}
	})
	return out, err
}

// funcScan walks one test function: which variables hold text read from a
// protected file, where it is read and where text is compared.
type funcScan struct {
	f               *ast.File
	fset            *token.FileSet
	dir             string
	consts          map[string]string
	tainted         map[string]bool
	reads, compares []token.Pos
	violations      []string
}

func (s *funcScan) mentions(es ...ast.Expr) bool {
	found := false
	for _, e := range es {
		ast.Inspect(e, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && s.tainted[id.Name] {
				found = true
			}
			return true
		})
	}
	return found
}

func (s *funcScan) assign(as *ast.AssignStmt) {
	if len(as.Lhs) == 0 || len(as.Rhs) == 0 {
		return
	}
	id, ok := as.Lhs[0].(*ast.Ident)
	if !ok {
		return
	}
	if call, ok := callsAny(as.Rhs[0], s.f, readFuncs()); ok && protectedLiteralIn(call.Args) {
		s.reads = append(s.reads, call.Pos())
		s.tainted[id.Name] = true
	} else if isTextDerivation(as.Rhs[0]) && s.mentions(as.Rhs...) {
		s.tainted[id.Name] = true // s := string(b), lines := strings.Split(s, ...)
	}
}

func (s *funcScan) binary(b *ast.BinaryExpr) {
	if isTextCompare(b) && s.mentions(b.X, b.Y) {
		s.compares = append(s.compares, b.Pos())
	}
	if b.Op != token.EQL && b.Op != token.NEQ {
		return
	}
	x, y := types.ExprString(b.X), types.ExprString(b.Y)
	if _, isLit := b.X.(*ast.BasicLit); x == y && !isLit {
		s.violations = append(s.violations, fmt.Sprintf("%s: %s %s %s compares a value with itself", s.fset.Position(b.Pos()), x, b.Op, y))
		return
	}
	if id, ok := b.X.(*ast.Ident); ok {
		if lit, ok := b.Y.(*ast.BasicLit); ok && s.consts[s.dir+":"+id.Name] == lit.Value {
			s.violations = append(s.violations, fmt.Sprintf("%s: const %s compared with its own literal %s", s.fset.Position(b.Pos()), id.Name, lit.Value))
		}
	}
}

func (s *funcScan) visit(n ast.Node) bool {
	switch n := n.(type) {
	case *ast.AssignStmt:
		s.assign(n)
	case *ast.BinaryExpr:
		s.binary(n)
	}
	if call, ok := callsAny(n, s.f, compareFuncs()); ok && s.mentions(call.Args...) {
		s.compares = append(s.compares, call.Pos())
	}
	return true
}

// textPinViolations implements check:no-text-pin-tests (C-07, D-060): a test
// function that reads prompts/, spec/ or AGENTS.md and compares the text, and
// any test comparison of a value with itself or of a package const with the
// literal it is declared as. Packages that read spec/AGENTS.md by design are
// exempt. Reads in a helper function and comparisons elsewhere are not linked.
func textPinViolations(root string) ([]string, error) {
	consts, err := constLiterals(root)
	if err != nil {
		return nil, err
	}
	var out []string
	err = eachGoFile(root, func(rel string) bool { return isTestFile(rel) && !textPinExempt(rel) }, func(rel string, fset *token.FileSet, f *ast.File) {
		for _, d := range f.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			sc := &funcScan{f: f, fset: fset, dir: path.Dir(rel), consts: consts, tainted: map[string]bool{}}
			ast.Inspect(fd.Body, sc.visit)
			out = append(out, sc.violations...)
			if len(sc.reads) > 0 && len(sc.compares) > 0 {
				out = append(out, fmt.Sprintf("%s: %s reads prompts/, spec/ or AGENTS.md and compares text", fset.Position(sc.reads[0]), fd.Name.Name))
			}
		}
	})
	sort.Strings(out)
	return out, err
}

// TestNoTextPinTests is check:no-text-pin-tests (C-07, D-060).
func TestNoTextPinTests(t *testing.T) {
	t.Parallel()
	v, err := textPinViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestNoTextPinTestsDetectsViolations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"a/read_test.go":               "package a\nimport (\"os\"; \"strings\"; \"testing\")\nfunc TestX(t *testing.T) {\n\tb, _ := os.ReadFile(\"../prompts/coder.md\")\n\tif !strings.Contains(string(b), \"commit\") { t.Fatal() }\n}\n",
		"a/join_test.go":               "package a\nimport (\"os\"; \"path/filepath\"; \"testing\")\nfunc TestY(t *testing.T) {\n\tb, _ := os.ReadFile(filepath.Join(\"..\", \"AGENTS.md\"))\n\tif string(b) != \"x\" { t.Fatal() }\n}\n",
		"a/self_test.go":               "package a\nimport \"testing\"\nconst Max = 5\nfunc TestZ(t *testing.T) {\n\tif Max != 5 { t.Fatal() }\n\tif Max != Max { t.Fatal() }\n}\n",
		"a/ok_test.go":                 "package a\nimport (\"os\"; \"testing\")\nfunc TestOK(t *testing.T) {\n\tb, err := os.ReadFile(\"spec/x.yaml\")\n\tif err != nil || len(b) == 0 { t.Fatal() }\n}\nfunc TestOther(t *testing.T) {\n\tc, _ := os.ReadFile(\"other.txt\")\n\tif string(c) != \"x\" { t.Fatal() }\n}\n",
		"internal/spec/lint/s_test.go": "package lint\nimport (\"os\"; \"strings\"; \"testing\")\nfunc TestS(t *testing.T) {\n\tb, _ := os.ReadFile(\"spec/x\")\n\t_ = strings.Contains(string(b), \"y\")\n}\n",
		"a/nontest.go":                 "package a\nimport \"os\"\nfunc f() { os.ReadFile(\"spec/x\") }\n",
	})
	v, err := textPinViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(v, "\n")
	for _, want := range []string{"read_test.go:4", "join_test.go:4", "self_test.go:5", "self_test.go:6"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if len(v) != 4 {
		t.Errorf("want exactly 4 violations (spec package exempt, reads without comparison and non-test files ignored), got %d:\n%s", len(v), joined)
	}
}
