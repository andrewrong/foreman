package repocheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strings"
	"testing"
)

const syncAdvanceMarker = "// sync-advance:"

// syncAdvanceViolations implements check:sync-advance (D-705): in a test file
// that synchronises with the fake clock (BlockUntil or AdvanceWhenBlocked), a
// bare Advance can pass before the goroutine under test has set its timer, and
// that goroutine then never wakes. An Advance must directly follow BlockUntil,
// or carry "// sync-advance: <reason>" on its line.
func syncAdvanceViolations(root string) ([]string, error) {
	var out []string
	err := eachGoFile(root, isTestFile, func(_ string, fset *token.FileSet, f *ast.File) {
		synced := false
		var bare []*ast.CallExpr
		follows := map[ast.Node]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				switch methodName(x) {
				case "BlockUntil", "AdvanceWhenBlocked":
					synced = true
				case "Advance":
					bare = append(bare, x)
				}
			case *ast.BlockStmt:
				markFollowers(x.List, follows)
			case *ast.CaseClause:
				markFollowers(x.Body, follows)
			case *ast.CommClause:
				markFollowers(x.Body, follows)
			}
			return true
		})
		if !synced {
			return
		}
		marked := markedLines(fset, f, syncAdvanceMarker+" ")
		for _, call := range bare {
			if pos := fset.Position(call.Pos()); !follows[call] && !marked[pos.Line] {
				out = append(out, fmt.Sprintf("%s: bare Advance can pass before the timer is set; use AdvanceWhenBlocked (or mark the line %q)", pos, syncAdvanceMarker+" <reason>"))
			}
		}
	})
	sort.Strings(out)
	return out, err
}

// methodName is the selected name of a call x.Name(...), or "".
func methodName(call *ast.CallExpr) string {
	if sel, ok := call.Fun.(*ast.SelectorExpr); ok {
		return sel.Sel.Name
	}
	return ""
}

// markFollowers records the statement-level calls that directly follow a
// BlockUntil statement in list.
func markFollowers(list []ast.Stmt, follows map[ast.Node]bool) {
	blocked := false
	for _, s := range list {
		var call *ast.CallExpr
		if e, ok := s.(*ast.ExprStmt); ok {
			call, _ = e.X.(*ast.CallExpr)
		}
		if call != nil && blocked {
			follows[call] = true
		}
		blocked = call != nil && methodName(call) == "BlockUntil"
	}
}

func TestSyncAdvance(t *testing.T) {
	t.Parallel()
	v, err := syncAdvanceViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range v {
		t.Error(s)
	}
}

// The first file is the shape of the hang in cpubudget (CI run of 62da89bc).
func TestSyncAdvanceDetectsViolations(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"a/x_test.go": "package a\nfunc f() {\n\tfk.BlockUntil(2)\n\tfk.Advance(p)\n\th := <-heavy\n\th.l.Release()\n\tfk.Advance(p)\n}\n",
		"a/y_test.go": "package a\nfunc f() {\n\tfk.AdvanceWhenBlocked(1, p)\n\tgo func() { fk.Advance(p) }()\n\tfk.Advance(p) // sync-advance:\n}\n",
		"a/ok_test.go": "package a\nfunc f() {\n\tfk.BlockUntil(1)\n\tfk.Advance(p)\n\tfk.Advance(p) // sync-advance: nothing waits\n" +
			"\tswitch {\n\tdefault:\n\t\tfk.BlockUntil(1)\n\t\tfk.Advance(p)\n\t}\n}\n",
		"a/nosync_test.go": "package a\nfunc f() { fk.Advance(p) }\n",
		"a/prod.go":        "package a\nfunc f() { fk.BlockUntil(1); g(); fk.Advance(p) }\n",
	})
	v, err := syncAdvanceViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range v {
		parts := strings.SplitN(strings.TrimPrefix(s, root+"/"), ":", 3)
		got = append(got, parts[0]+":"+parts[1])
	}
	if want := "a/x_test.go:7 a/y_test.go:4 a/y_test.go:5"; strings.Join(got, " ") != want {
		t.Errorf("violations at %v, want %s", got, want)
	}
}
