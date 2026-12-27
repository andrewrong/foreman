package draft

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// Files is lifecycle.Deps.Files over the home (D-526): the daemon's half of
// attachments. keep=true takes the files of a draft that passed, keep=false
// drops those of a rejected one.
func Files(home string) func(raw []byte, keep bool) []string {
	return func(raw []byte, keep bool) []string {
		if !keep {
			dropStaged(home, raw)
			return nil
		}
		return takeStaged(home, raw)
	}
}

// takeStaged is the daemon's half of attachments (D-526): for a draft that
// names design files it checks the staged copy next to the draft again (the
// inbox is written by sandboxed peers, so what `draft submit` checked proves
// nothing) and moves it to attach/<req_id>. It returns the problems that
// reject the draft; with none the files are where sessions read them. A draft
// whose staged copy is gone but whose stored copy is complete was moved by an
// earlier pass that then failed to store the requirement.
func takeStaged(home string, raw []byte) []string {
	d, err := validate.DecodeDraft(raw)
	design := d.AllDesign()
	if err != nil || len(design) == 0 {
		return nil
	}
	stage, final := StageDir(home, d.ReqID), filepath.Join(AttachRoot(home), d.ReqID)
	if _, err := os.Lstat(stage); errors.Is(err, os.ErrNotExist) {
		if len(stagedProblems(final, design)) == 0 {
			return nil
		}
		return []string{"design: E-SPEC.design.file: the files of the design list did not arrive with the draft; run foreman draft submit again"}
	}
	if p := stagedProblems(stage, design); len(p) > 0 {
		return p
	}
	if p := privateStaged(home, stage, d); len(p) > 0 {
		return p
	}
	if err := os.MkdirAll(AttachRoot(home), 0o700); err != nil {
		return []string{fmt.Sprintf("design: E-SPEC.design.file: cannot store the files: %v", err)}
	}
	if err := os.RemoveAll(final); err != nil { // leftovers of a requirement that never reached the database
		return []string{fmt.Sprintf("design: E-SPEC.design.file: cannot store the files: %v", err)}
	}
	if err := os.Rename(stage, final); err != nil {
		return []string{fmt.Sprintf("design: E-SPEC.design.file: cannot store the files: %v", err)}
	}
	return nil
}

// stagedProblems is what is wrong with dir as the file set of design: exactly
// the listed names, each a regular file (not a link) within the size caps.
func stagedProblems(dir string, design []model.Design) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []string{fmt.Sprintf("design: E-SPEC.design.file: no staged files next to the draft: %v", err)}
	}
	want := map[string]bool{}
	for _, f := range design {
		want[f.Name()] = true
	}
	var out []string
	have := map[string]bool{}
	total := int64(0)
	for _, e := range entries {
		name := e.Name()
		have[name] = true
		if !want[name] {
			out = append(out, fmt.Sprintf("design: E-SPEC.design.name: staged file %q is not in the draft's design list", name))
			continue
		}
		fi, err := os.Lstat(filepath.Join(dir, name))
		switch {
		case err != nil:
			out = append(out, fmt.Sprintf("design[%s]: E-SPEC.design.file: %v", name, err))
		case !fi.Mode().IsRegular():
			out = append(out, fmt.Sprintf("design[%s]: E-SPEC.design.path: the staged file is not a regular file", name))
		case fi.Size() > validate.MaxDesignFile:
			out = append(out, fmt.Sprintf("design[%s]: E-SPEC.design.size: %d bytes, over %d", name, fi.Size(), validate.MaxDesignFile))
		default:
			total += fi.Size()
		}
	}
	for _, f := range design {
		if !have[f.Name()] {
			out = append(out, fmt.Sprintf("design[%s]: E-SPEC.design.file: the file did not arrive with the draft", f.Path))
		}
	}
	if total > validate.MaxDesignTotal {
		out = append(out, fmt.Sprintf("design: E-SPEC.design.size: files total %d bytes, over %d", total, validate.MaxDesignTotal))
	}
	return out
}

// dropStaged removes the staged files of a draft that leaves the inbox without
// being stored. The id comes from the draft's own decoded req_id and is used
// only when it is a plain name.
func dropStaged(home string, raw []byte) {
	d, err := validate.DecodeDraft(raw)
	if err != nil || d.ReqID == "" || d.ReqID != filepath.Base(d.ReqID) || strings.HasPrefix(d.ReqID, ".") {
		return
	}
	os.RemoveAll(StageDir(home, d.ReqID))
}
