// Package verify implements "foreman verify" (D-225): the checks a change must
// pass before it is committed, scoped to what the change touches.
package verify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/ops"
)

// listedPackage is the part of "go list -json" the plan needs.
type listedPackage struct {
	ImportPath   string
	Dir          string
	Imports      []string
	TestImports  []string
	XTestImports []string
}

// Plan is what a run will do.
type Plan struct {
	Changed    []string // import paths of packages with changed files
	Dependents []string // direct reverse dependents not already changed
	Always     []string // patterns from [verify] always
	Suites     []string // names of triggered conditional suites
	TestArgs   []string // the one go test invocation's package arguments
	VetArgs    []string // changed + dependents
	GoFiles    []string // changed .go files that still exist
	Files      []string // all changed files that still exist
}

// goList lists the module's packages; a repository without go.mod has none.
func goList(ctx context.Context, root string) ([]listedPackage, error) {
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		return nil, nil
	}
	cmd := exec.CommandContext(ctx, "go", "list", "-e", "-json", "./...")
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, &listError{err: err, stderr: stderr.String()}
	}
	var pkgs []listedPackage
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p listedPackage
		if err := dec.Decode(&p); err == io.EOF {
			break
		} else if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

type listError struct {
	err    error
	stderr string
}

func (e *listError) Error() string {
	return "go list: " + e.err.Error() + ": " + strings.TrimSpace(e.stderr)
}

// MakePlan computes the plan for the changed files (repo-relative, slashes).
func MakePlan(root string, cfg ops.Config, changed []string, pkgs []listedPackage) Plan {
	var p Plan
	for _, f := range changed {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(f))); err != nil {
			continue
		}
		p.Files = append(p.Files, f)
		if strings.HasSuffix(f, ".go") {
			p.GoFiles = append(p.GoFiles, f)
		}
	}
	changedSet := changedPackages(root, changed, pkgs)
	listed := map[string]bool{}
	for _, pk := range pkgs {
		listed[pk.ImportPath] = true
	}
	for ip := range changedSet {
		if listed[ip] {
			p.Changed = append(p.Changed, ip)
		}
	}
	sort.Strings(p.Changed)
	p.Dependents = sorted(dependents(pkgs, changedSet))
	p.Always = append(p.Always, cfg.Verify.Always...)
	args := map[string]bool{}
	for _, a := range p.Always {
		args[a] = true
	}
	for _, s := range cfg.Verify.Suites {
		if anyUnder(changed, s.When) {
			p.Suites = append(p.Suites, s.Name)
			for _, a := range s.Packages {
				args[a] = true
			}
		}
	}
	p.VetArgs = append(append([]string{}, p.Changed...), p.Dependents...)
	for _, a := range p.VetArgs {
		args[a] = true
	}
	p.TestArgs = sorted(args)
	return p
}

func sorted(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// anyUnder reports whether a changed path equals or is below a prefix, by
// path segment.
func anyUnder(files, prefixes []string) bool {
	for _, f := range files {
		for _, pre := range prefixes {
			pre = strings.TrimSuffix(pre, "/")
			if f == pre || strings.HasPrefix(f, pre+"/") {
				return true
			}
		}
	}
	return false
}

// changedPackages maps changed files to the import paths of the packages
// that contain them. A .go file whose directory is no longer a package (the
// package was deleted) maps to the import path it had, so that the packages
// still importing it are found; such paths are not listed packages.
func changedPackages(root string, changed []string, pkgs []listedPackage) map[string]bool {
	byDir := map[string]string{} // repo-relative dir -> import path
	module := ""
	for _, pk := range pkgs {
		rel, err := filepath.Rel(root, pk.Dir)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		byDir[rel] = pk.ImportPath
		if rel == "." {
			module = pk.ImportPath
		} else if strings.HasSuffix(pk.ImportPath, "/"+rel) {
			module = strings.TrimSuffix(pk.ImportPath, "/"+rel)
		}
	}
	set := map[string]bool{}
	for _, f := range changed {
		d := path.Dir(f)
		if strings.HasSuffix(f, ".go") && module != "" {
			if ip, ok := byDir[d]; ok {
				set[ip] = true
			} else if d == "." {
				set[module] = true
			} else {
				set[module+"/"+d] = true
			}
			continue
		}
		for ; ; d = path.Dir(d) {
			if ip, ok := byDir[d]; ok {
				set[ip] = true
				break
			}
			if d == "." || d == "/" {
				break
			}
		}
	}
	return set
}

// dependents returns the packages that import a changed package directly,
// in their code or in their tests.
func dependents(pkgs []listedPackage, changedSet map[string]bool) map[string]bool {
	out := map[string]bool{}
	for _, pk := range pkgs {
		if changedSet[pk.ImportPath] {
			continue
		}
		for _, imps := range [][]string{pk.Imports, pk.TestImports, pk.XTestImports} {
			for _, i := range imps {
				if changedSet[i] {
					out[pk.ImportPath] = true
				}
			}
		}
	}
	return out
}
