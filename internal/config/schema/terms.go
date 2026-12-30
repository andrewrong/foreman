package schema

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/andrewrong/privguard"
)

// TermsFile is the global sensitive-terms list inside Dir (CF-13).
const TermsFile = "sensitive-terms.txt"

// ProjectTermsSuffix ends the name of a project's own terms list,
// config/projects/<project>.terms.txt (D-127 2). It is not a config file, so
// Load skips it.
const ProjectTermsSuffix = ".terms.txt"

// TermsPaths are the sensitive-terms lists that apply to project under home:
// the global one and, with a project, its own.
func TermsPaths(home, project string) []string {
	paths := []string{filepath.Join(home, Dir, TermsFile)}
	if project != "" {
		paths = append(paths, filepath.Join(home, Dir, ProjectsDir, project+ProjectTermsSuffix))
	}
	return paths
}

// RequireGlobalTerms fails when the owner's global list is gone, which must not
// read as an empty list (D-662). A list that exists but cannot be read is left
// to the loader, which fails closed. The error names no path.
func RequireGlobalTerms(home string) error {
	if _, err := os.Stat(TermsPaths(home, "")[0]); errors.Is(err, fs.ErrNotExist) {
		return errors.New("the owner's global sensitive-terms list is missing: restore config/" + TermsFile +
			" (comment lines alone are enough)")
	}
	return nil
}

// ExitProjectHeld is the exit code of `foreman config check` when the config
// loads and some project is held: the keeper's preflights accept it, so one
// project's fault never blocks a release or an edit (D-692).
const ExitProjectHeld = 3

// HeldByTerms names every project that declares its own list (require_terms)
// while the list is missing, unreadable or without a word. It is not a load
// error: only that project is held (D-692).
func HeldByTerms(home string, e *Effective) error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(e.Projects)) {
		rel := ProjectsDir + "/" + name + ProjectTermsSuffix
		if e.Projects[name].RequireTerms && privguard.StateOfTerms(filepath.Join(home, Dir, filepath.FromSlash(rel))) != privguard.TermsFilled {
			errs = append(errs, fmt.Errorf("项目 %s 被挂起（其他项目照常）：%s/%s%s 设了 require_terms，但 %s 缺失、读不了或没有词", name, ProjectsDir, name, projectExt, rel))
		}
	}
	return errors.Join(errs...)
}
