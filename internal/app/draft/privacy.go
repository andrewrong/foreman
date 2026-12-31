package draft

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/config/schema"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
	"github.com/andrewrong/privguard"
)

const privateCode = "E-SPEC.input.private"

const privateFix = "a draft must not carry private data: keep the format and replace the value with an invented one " +
	"(never adjust the real one; addresses from 192.0.2.0/24, domains example.com or *.test; a home directory in `source` as ~/...)"

// loadTerms is the owner's global and the project's sensitive-terms lists; a
// missing global list is an error (D-662); home "" has no lists.
func loadTerms(home, project string) ([]string, error) {
	if home == "" {
		return nil, nil
	}
	if err := schema.RequireGlobalTerms(home); err != nil {
		return nil, err
	}
	return leaks.LoadTerms(schema.TermsPaths(home, project)...)
}

// TextCheck is the privguard check of the draft fields that end up in commit
// messages and PR text (D-459): the P2 rules plus the terms lists. A list that
// cannot be read stops the draft, like every other text that would leave the
// machine (D-124 4).
func TextCheck(home, project string) func(field, text string) []string {
	return func(field, text string) []string {
		terms, err := loadTerms(home, project)
		if err == nil {
			var out []string
			err = leaks.Safely(func() (failed error) {
				out, failed = privguard.FieldProblems(terms, field, text)
				return failed
			})
			if err == nil {
				return out
			}
		}
		return []string{fmt.Sprintf("%s: privguard cannot check this text (%v)", field, err)}
	}
}

// PrivacyCheck judges a draft's texts with the push gate's scanner and the
// owner's global and the project's sensitive-terms lists (D-649). home "" has
// no lists. The problems name the field, the rule, the kind and the line, and
// never the matched text. Lists that cannot be read refuse the draft.
func PrivacyCheck(home, project string) func([]validate.DraftText) []string {
	return func(texts []validate.DraftText) []string {
		terms, err := loadTerms(home, project)
		var sc *privguard.Scanner
		if err == nil {
			sc, err = leaks.NewScanner(privguard.Config{Literals: terms})
		}
		if err != nil {
			return []string{fmt.Sprintf("draft: %s: privguard cannot check this draft (%v)", privateCode, err)}
		}
		var out []string
		for _, t := range texts {
			// A draft cannot exempt itself from the secret rules.
			text := strings.ReplaceAll(t.Text, "gitleaks:allow", "")
			for _, f := range sc.ScanText(t.Field, text) {
				out = append(out, fmt.Sprintf("%s: %s: privguard %s %s on line %d; %s", t.Field, privateCode, f.Rule, f.Kind, f.Line, privateFix))
			}
		}
		return out
	}
}

// privateFiles is PrivacyCheck over the text design files of raw, files being
// name -> bytes. A file is named by its place in the design list: its name
// may itself be private. Images are not read.
func privateFiles(home string, d model.Draft, files map[string][]byte) []string {
	var texts []validate.DraftText
	for i, f := range d.AllDesign() {
		switch strings.ToLower(path.Ext(f.Path)) {
		case ".html", ".css", ".svg":
			if b, ok := files[f.Name()]; ok {
				texts = append(texts, validate.DraftText{Field: fmt.Sprintf("design[%d].file", i), Text: string(b)})
			}
		}
	}
	if len(texts) == 0 {
		return nil
	}
	return PrivacyCheck(home, model.ProjectOf(d.ReqID))(texts)
}

// privateStaged is privateFiles over the staged copies in dir, which
// stagedProblems has passed.
func privateStaged(home, dir string, d model.Draft) []string {
	files := map[string][]byte{}
	for _, f := range d.AllDesign() {
		b, err := os.ReadFile(filepath.Join(dir, f.Name()))
		if err != nil {
			return []string{fmt.Sprintf("design: E-SPEC.design.file: %v", firstLine(err.Error()))}
		}
		files[f.Name()] = b
	}
	return privateFiles(home, d, files)
}
