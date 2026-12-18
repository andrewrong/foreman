package repocheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"testing"
)

// hardTmpViolations implements check:no-hard-tmp-mkdir (D-529): no test makes
// a directory with os.MkdirTemp("/tmp", ...). Such directories (fm*, fmw* with
// their go caches and node_modules) are tens of GB of SSD writes a day; they
// must go through testkit.ShortRoot / testkit.ShortDir / shorttmp.TestRoot,
// which follow tmp_root and fall back to /tmp.
func hardTmpViolations(root string) ([]string, error) {
	var out []string
	err := eachGoFile(root, isTestFile, func(rel string, fset *token.FileSet, f *ast.File) {
		name, ok := importName(f, "os")
		if !ok {
			return
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := isPkgCall(n, name, "MkdirTemp")
			if !ok || len(call.Args) == 0 {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if s, err := strconv.Unquote(lit.Value); err == nil && s == "/tmp" {
					out = append(out, fmt.Sprintf("%s: os.MkdirTemp(\"/tmp\", ...); use testkit.ShortRoot()", fset.Position(call.Pos())))
				}
			}
			return true
		})
	})
	sort.Strings(out)
	return out, err
}

func TestNoHardTmpMkdir(t *testing.T) {
	t.Parallel()
	v, err := hardTmpViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

func TestNoHardTmpMkdirDetectsViolations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"a/x_test.go":  "package a\nimport \"os\"\nfunc f() { os.MkdirTemp(\"/tmp\", \"fm\") }\n",
		"a/y_test.go":  "package a\nimport o \"os\"\nfunc f() { o.MkdirTemp(\"/tmp\", \"fm\") }\n",
		"a/ok_test.go": "package a\nimport \"os\"\nfunc f() { os.MkdirTemp(root(), \"fm\"); os.MkdirTemp(\"\", \"fm\") }\nfunc root() string { return \"\" }\n",
		"a/prod.go":    "package a\nimport \"os\"\nfunc f() { os.MkdirTemp(\"/tmp\", \"fm\") }\n",
	})
	v, err := hardTmpViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(v) != 2 {
		t.Fatalf("want 2 violations (the two tests), got %d: %v", len(v), v)
	}
}
