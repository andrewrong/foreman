package privguard

import "fmt"

// FieldProblems checks one named text field that foreman later copies into a
// commit message or PR text (D-459) with the P2 text rules plus terms (the
// owner's sensitive-terms lists, already loaded). One problem per finding,
// naming the field, the rule, the kind and the line, with the fixed hint; the
// matched text is never repeated.
func FieldProblems(terms []string, field, text string) ([]string, error) {
	sc, err := New(Config{Literals: terms})
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range sc.ScanText(field, text) {
		msg := fmt.Sprintf("%s: privguard %s %s on line %d would be refused in the commit message or PR text; reword it without the matched text", field, f.Rule, f.Kind, f.Line)
		if h := Hint(f.Kind); h != "" {
			msg += " (" + h + ")"
		}
		out = append(out, msg)
	}
	return out, nil
}
