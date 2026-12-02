package check

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/sandbox/policy"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// AffectedPlaceholder is the argv element of a project's l0 command that is
// replaced by the Go packages the step's changed files affect (D-100 ②).
const AffectedPlaceholder = "{affected_go_packages}"

// allPackages is what the placeholder becomes when the affected set cannot or
// must not be narrowed.
const allPackages = "./..."

// goListArgv lists every package with the fields the reverse lookup needs.
func goListArgv() []string {
	return []string{"go", "list", "-e", "-json=ImportPath,Module,Deps,TestImports,XTestImports", allPackages}
}

type listedPkg struct {
	ImportPath   string
	Module       *struct{ Path string }
	Deps         []string
	TestImports  []string
	XTestImports []string
}

// AffectedPackages is the method of the "affected packages" step of optdesk's
// ci-go.yml: the directories of the changed .go files are mapped to import
// paths, and every package that is one of them, or lists one in its Deps,
// TestImports or XTestImports, is affected. list is the JSON stream of
// `go list -e -json=ImportPath,Module,Deps,TestImports,XTestImports ./...`.
// The result is sorted, in "./dir" form relative to the module ("." for its
// root); it is empty when no .go file changed.
func AffectedPackages(list []byte, changed []string) ([]string, error) {
	var pkgs []listedPkg
	dec := json.NewDecoder(bytes.NewReader(list))
	for {
		var p listedPkg
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, fmt.Errorf("go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	if len(pkgs) == 0 {
		return nil, nil // nothing to test at all
	}
	mod := ""
	for _, p := range pkgs {
		if p.Module != nil && p.Module.Path != "" {
			mod = p.Module.Path
			break
		}
	}
	if mod == "" {
		return nil, fmt.Errorf("go list output names no module")
	}
	dirs := map[string]bool{}
	for _, f := range changed {
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		d := path.Dir(f)
		if d == "." {
			dirs[mod] = true
		} else {
			dirs[mod+"/"+d] = true
		}
	}
	var out []string
	for _, p := range pkgs {
		if dirs[p.ImportPath] || touches(dirs, p.Deps) || touches(dirs, p.TestImports) || touches(dirs, p.XTestImports) {
			out = append(out, "."+strings.TrimPrefix(p.ImportPath, mod))
		}
	}
	sort.Strings(out)
	return out, nil
}

func touches(set map[string]bool, imports []string) bool {
	for _, i := range imports {
		if set[i] {
			return true
		}
	}
	return false
}

// hasPlaceholder reports whether any command uses AffectedPlaceholder.
func hasPlaceholder(cmds [][]string) bool {
	for _, argv := range cmds {
		for _, a := range argv {
			if a == AffectedPlaceholder {
				return true
			}
		}
	}
	return false
}

// resolveAffected computes the package set once for a Run: ./... when a
// changed file matches fullOn (or go list fails: the narrowing is an
// optimisation, never a reason to skip tests), else the affected packages,
// which may be none. dir is the Go root (relative to the checkout) and files
// are relative to it. note says why, for the log.
func resolveAffected(ctx context.Context, env Env, pol policy.Policy, dir string, files, fullOn []string) (pkgs []string, note string) {
	var rules []model.Guardrail
	for _, g := range fullOn {
		rules = append(rules, model.Guardrail{ID: g, Glob: g})
	}
	if hits := model.Hits(rules, files); len(hits) > 0 {
		return []string{allPackages}, "l0_full_on matched " + strings.Join(hits, ", ")
	}
	var out, errOut bytes.Buffer
	exit, err := env.runGoList(ctx, pol, dir, &out, &errOut)
	if err != nil || exit.Signaled || exit.Code != 0 {
		return []string{allPackages}, "go list failed, running everything: " + strings.TrimSpace(tail(errOut.String()))
	}
	pkgs, err = AffectedPackages(out.Bytes(), files)
	if err != nil {
		return []string{allPackages}, err.Error() + ", running everything"
	}
	return pkgs, fmt.Sprintf("%d affected package(s)", len(pkgs))
}

func tail(s string) string {
	if len(s) > 300 {
		return s[len(s)-300:]
	}
	return s
}

// expand replaces the placeholder element of argv by pkgs.
func expand(argv, pkgs []string) []string {
	var out []string
	for _, a := range argv {
		if a == AffectedPlaceholder {
			out = append(out, pkgs...)
		} else {
			out = append(out, a)
		}
	}
	return out
}

// runGoList runs the package listing in dir: through the sandbox launcher, or
// through env.goList where a caller already runs inside the sandbox (the
// session's L0 script, D-221).
func (e Env) runGoList(ctx context.Context, pol policy.Policy, dir string, out, errOut io.Writer) (launch.Exit, error) {
	if e.goList != nil {
		return e.goList(ctx, dir, out, errOut)
	}
	return e.Launcher.Run(ctx, pol, goListArgv(), launch.IO{Stdout: out, Stderr: errOut, Dir: dir})
}
