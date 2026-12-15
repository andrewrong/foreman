package app

import (
	"fmt"

	"github.com/andrewrong/foreman/internal/privguard"
)

// draftTextCheck is the privguard check of the draft fields that end up in
// commit messages and PR text (D-459): the P2 rules plus the owner's global and
// the project's sensitive-terms lists. A terms list that cannot be read stops
// the draft, like every other text that would leave the machine (D-124 4).
func draftTextCheck(home, project string) func(field, text string) []string {
	return func(field, text string) []string {
		terms, err := privguard.LoadTermsAll(TermsPath(home), ProjectTermsPath(home, project))
		if err == nil {
			var out []string
			if out, err = privguard.FieldProblems(terms, field, text); err == nil {
				return out
			}
		}
		return []string{fmt.Sprintf("%s: privguard cannot check this text (%v)", field, err)}
	}
}
