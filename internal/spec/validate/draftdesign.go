package validate

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// Caps on the design files a draft attaches (D-524). Screenshots travel as
// files beside the draft, not inline, so the per-file and total caps are bytes
// on disk; app/draft checks them against the real files.
const (
	MaxDesignFiles = 12
	MaxDesignFile  = 2 << 20
	MaxDesignTotal = 8 << 20
	maxDesignNote  = 200
)

var (
	designName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
)

// designProblems checks the optional design attachments of a draft (D-524). A
// path is relative and clean (no .., no leading /, one slash between parts),
// the type one of html css svg png jpg jpeg, the file name plain and unique
// (sessions get the files flat under their base name).
func designProblems(files []model.Design) []string {
	var out []string
	if len(files) > MaxDesignFiles {
		out = append(out, fmt.Sprintf("design: E-SPEC.design.count: %d files, over %d; attach the source and the key screenshots only", len(files), MaxDesignFiles))
	}
	seen := map[string]bool{}
	for i, f := range files {
		p := f.Path
		label := fmt.Sprintf("design[%d]", i+1)
		if !DesignPathOK(p) {
			out = append(out, fmt.Sprintf("%s: E-SPEC.design.path: %q must be a clean relative path inside the draft's directory (no .., no absolute path)", label, p))
			continue
		}
		name := f.Name()
		if !designExt(strings.ToLower(path.Ext(name))) {
			out = append(out, fmt.Sprintf("%s: E-SPEC.design.type: %q is not html, css, svg, png, jpg or jpeg", label, p))
		}
		if !designName.MatchString(name) {
			out = append(out, fmt.Sprintf("%s: E-SPEC.design.name: file name %q must be letters, digits, . _ - and not start with a dot", label, name))
		} else if seen[name] {
			out = append(out, fmt.Sprintf("%s: E-SPEC.design.name: another attachment is already named %q; names must be unique", label, name))
		}
		seen[name] = true
		if len(f.Note) > maxDesignNote {
			out = append(out, fmt.Sprintf("%s: E-SPEC.design.name: note is over %d characters", label, maxDesignNote))
		}
	}
	return out
}

// DesignPathOK is whether p is a clean relative path that stays inside the
// draft's directory.
func DesignPathOK(p string) bool {
	return p != "" && !strings.Contains(p, `\`) && !path.IsAbs(p) && path.Clean(p) == p && p != ".." && !strings.HasPrefix(p, "../")
}

func designExt(ext string) bool {
	switch ext {
	case ".html", ".css", ".svg", ".png", ".jpg", ".jpeg":
		return true
	}
	return false
}
