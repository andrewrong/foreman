package validate

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// privacyProblems hands every string of the draft, parts included, to
// env.PrivacyCheck under its JSON field name (D-649). The draft is walked as
// JSON so that a field added to it is scanned without being listed here.
func privacyProblems(d model.Draft, env LocalEnv) []string {
	if env.PrivacyCheck == nil {
		return nil
	}
	var v any
	raw, err := json.Marshal(d)
	if err == nil {
		err = json.Unmarshal(raw, &v)
	}
	if err != nil {
		return []string{fmt.Sprintf("draft: E-SPEC.input.private: cannot read the draft's texts: %v", err)}
	}
	var texts []DraftText
	var walk func(field string, v any)
	walk = func(field string, v any) {
		switch x := v.(type) {
		case string:
			texts = append(texts, DraftText{Field: field, Text: x})
		case []any:
			for i, e := range x {
				walk(fmt.Sprintf("%s[%d]", field, i), e)
			}
		case map[string]any:
			for _, k := range slices.Sorted(maps.Keys(x)) {
				name := k
				if field != "" {
					name = field + "." + k
				}
				walk(name, x[k])
			}
		}
	}
	walk("", v)
	return env.PrivacyCheck(texts)
}
