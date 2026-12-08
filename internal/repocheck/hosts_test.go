package repocheck

import (
	"fmt"
	"go/ast"
	"go/token"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// hostOwners maps an external service host to the only directory that may
// name it in a non-test Go string literal (D-096). A new external service
// adds one row.
func hostOwners() map[string]string {
	return map[string]string{
		"api.telegram.org": "internal/notify/telegram", // gitleaks:allow host table, not a key
		"api.github.com":   "internal/forge",
	}
}

// httpAllowed lists the directories that may build outbound HTTP clients or
// requests (D-097). internal/api is the local Unix-socket server and client;
// internal/keeper/supervise and internal/prod/tools probe loopback health URLs only.
func httpAllowed() []string {
	return []string{"internal/forge", "internal/harness", "internal/notify", "internal/api", "internal/keeper/supervise", "internal/prod/tools"}
}

func under(rel, dir string) bool { return strings.HasPrefix(rel, dir+"/") }

func underAny(rel string, dirs []string) bool {
	for _, d := range dirs {
		if under(rel, d) {
			return true
		}
	}
	return false
}

// httpFuncs are the net/http functions that send a request or build one.
func httpFuncs() map[string]bool {
	return map[string]bool{"NewRequest": true, "NewRequestWithContext": true, "Get": true, "Post": true, "Head": true, "PostForm": true}
}

// hostViolations implements check:service-hosts-confined (D-096, D-097).
func hostViolations(root string) ([]string, error) {
	var out []string
	err := eachGoFile(root, func(rel string) bool { return !isTestFile(rel) }, func(rel string, fset *token.FileSet, f *ast.File) {
		httpName, usesHTTP := importName(f, "net/http")
		httpOK := underAny(rel, httpAllowed())
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				s, err := strconv.Unquote(lit.Value)
				for host, dir := range hostOwners() {
					if err == nil && strings.Contains(s, host) && !under(rel, dir) {
						out = append(out, fmt.Sprintf("%s: %s outside %s", fset.Position(lit.Pos()), host, dir))
					}
				}
			}
			if !usesHTTP || httpOK {
				return true
			}
			if sel, ok := n.(*ast.SelectorExpr); ok {
				if id, ok := sel.X.(*ast.Ident); ok && id.Name == httpName &&
					(sel.Sel.Name == "Client" || sel.Sel.Name == "DefaultClient" || httpFuncs()[sel.Sel.Name]) {
					out = append(out, fmt.Sprintf("%s: net/http %s outside %s", fset.Position(sel.Pos()), sel.Sel.Name, strings.Join(httpAllowed(), ", ")))
				}
			}
			return true
		})
	})
	sort.Strings(out)
	return out, err
}

func TestServiceHostsConfined(t *testing.T) {
	t.Parallel()
	got, err := hostViolations(repoRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range got {
		t.Error(v)
	}
}

func TestServiceHostsConfinedDetects(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{
		"internal/forge/ok.go":           "package forge\nimport \"net/http\"\nvar _ = http.Client{}\nconst h = \"https://api.github.com\"\n",
		"internal/notify/telegram/ok.go": "package t\nconst h = \"https://api.telegram.org\"\n",
		"internal/api/ok.go":             "package api\nimport \"net/http\"\nvar _, _ = http.NewRequest(\"GET\", \"x\", nil)\n",
		"internal/x/bad.go":              "package x\nimport \"net/http\"\nvar _, _ = http.Get(\"u\")\nvar c = &http.Client{}\nvar d = http.DefaultClient\nconst h = \"https://api.telegram.org/bot\"\n",
		"internal/y/bad_test.go":         "package y\nimport \"net/http\"\nvar _, _ = http.Get(\"u\")\n",
		"internal/z/server.go":           "package z\nimport \"net/http\"\nvar _ http.Handler\nconst g = \"api.github.com\"\n",
	})
	got, err := hostViolations(root)
	if err != nil {
		t.Fatal(err)
	}
	perFile := map[string]int{}
	for _, v := range got {
		perFile[v[:strings.Index(v, ".go")+3]]++
	}
	for file, n := range map[string]int{"internal/x/bad.go": 4, "internal/z/server.go": 1} {
		found := 0
		for f, c := range perFile {
			if strings.HasSuffix(f, file) {
				found = c
			}
		}
		if found != n {
			t.Errorf("%s: %d violations, want %d (all: %v)", file, found, n, got)
		}
	}
	if len(perFile) != 2 {
		t.Errorf("violations in %d files, want 2: %v", len(perFile), got)
	}
}
