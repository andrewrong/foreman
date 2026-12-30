package schema

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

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

// requiredTerms refuses a project that declares its own list (require_terms)
// while the list is missing, unreadable or without a word (D-692).
func requiredTerms(root string, p Project) error {
	rel := ProjectsDir + "/" + p.Name + ProjectTermsSuffix
	if !p.RequireTerms || privguard.StateOfTerms(filepath.Join(root, filepath.FromSlash(rel))) == privguard.TermsFilled {
		return nil
	}
	return fmt.Errorf("%s/%s%s: require_terms is set but %s is missing, unreadable or has no word", ProjectsDir, p.Name, projectExt, rel)
}
