package draft

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/validate"
)

// designFiles reads the design files a draft names (D-524), relative to dir,
// the draft's own directory. A file is read through its resolved path, which
// must stay inside dir (a link out is E-SPEC.design.path), and must exist
// (E-SPEC.design.file) within the size caps (E-SPEC.design.size). It returns
// name -> bytes and what is wrong. Paths that failed the draft's own rules are
// left to the validator.
func designFiles(dir string, raw []byte) (map[string][]byte, []string) {
	d, err := validate.DecodeDraft(raw)
	design := d.AllDesign()
	if err != nil || len(design) == 0 {
		return nil, nil
	}
	base, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, []string{fmt.Sprintf("design: E-SPEC.design.file: the draft's directory is unreadable: %v", err)}
	}
	out := map[string][]byte{}
	var problems []string
	total := 0
	for _, f := range design {
		if !validate.DesignPathOK(f.Path) {
			continue
		}
		real, err := filepath.EvalSymlinks(filepath.Join(base, filepath.FromSlash(f.Path)))
		if err != nil {
			problems = append(problems, fmt.Sprintf("design[%s]: E-SPEC.design.file: no such file next to the draft: %v", f.Path, firstLine(err.Error())))
			continue
		}
		if rel, err := filepath.Rel(base, real); err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			problems = append(problems, fmt.Sprintf("design[%s]: E-SPEC.design.path: the file resolves outside the draft's directory", f.Path))
			continue
		}
		st, err := os.Stat(real)
		if err != nil || !st.Mode().IsRegular() {
			problems = append(problems, fmt.Sprintf("design[%s]: E-SPEC.design.file: not a regular file", f.Path))
			continue
		}
		if st.Size() > validate.MaxDesignFile {
			problems = append(problems, fmt.Sprintf("design[%s]: E-SPEC.design.size: %d bytes, over %d; shrink the screenshot or crop it", f.Path, st.Size(), validate.MaxDesignFile))
			continue
		}
		b, err := os.ReadFile(real)
		if err != nil {
			problems = append(problems, fmt.Sprintf("design[%s]: E-SPEC.design.file: %v", f.Path, firstLine(err.Error())))
			continue
		}
		total += len(b)
		out[f.Name()] = b
	}
	if total > validate.MaxDesignTotal {
		problems = append(problems, fmt.Sprintf("design: E-SPEC.design.size: files total %d bytes, over %d", total, validate.MaxDesignTotal))
	}
	return out, problems
}
