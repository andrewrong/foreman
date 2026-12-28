package lifecycle

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// CheckDraft is every problem the inbox would reject the draft file for, in
// the order the inbox lists them (`foreman draft check`). It is the inbox's own
// judgement and only reads: the Drafts may sit on a read-only database.
func (dr *Drafts) CheckDraft(ctx context.Context, raw []byte) []string {
	problems, _, _, _ := dr.judgeDraftNotes(ctx, raw)
	return problems
}

// CheckDraftNotes is CheckDraft plus the checks that were skipped (D-309): the
// programs of command items are resolved in the project's check environment
// when one is reachable, and a note says so when not.
func (dr *Drafts) CheckDraftNotes(ctx context.Context, raw []byte) (problems, notes []string) {
	problems, _, _, note := dr.judgeDraftNotes(ctx, raw)
	if note != "" {
		notes = append(notes, note)
	}
	return problems, notes
}

// DraftWarnings are the advisories `foreman draft check` prints for a draft
// the inbox accepts but that is likely to go wrong.
//
// Wiring (D-305) is the project's [draft] rule: a draft whose current names an
// input module (a page or compute package) but no production wiring module
// builds an input nothing reads. A zero Wiring turns that rule off.
func DraftWarnings(raw []byte, wiring Wiring) []string {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return nil
	}
	var out []string
	if n := len(d.Parts); n > SuggestedBundleParts {
		out = append(out, fmt.Sprintf("the bundle has %d parts: nothing goes live until all are done and a stuck part holds the rest, so aim for 2 to %d (merge small parts, or file independent work on its own)", n, SuggestedBundleParts))
	}
	for k, b := range d.Bodies() {
		note := ""
		if d.Parts != nil {
			note = fmt.Sprintf("部分 %d：", k+1)
		}
		for _, w := range bodyWarnings(b, wiring) {
			out = append(out, note+w)
		}
	}
	return out
}

// bodyWarnings are DraftWarnings of one draft body: a plain draft or a part.
func bodyWarnings(d model.Draft, wiring Wiring) []string {
	var out []string
	if w := wiring.missing(d); w != "" {
		out = append(out, w)
	}
	if validate.ExternalInputWithoutSamples(d) {
		out = append(out, "the draft text says it parses or consumes an external tool, API or format, but inputs is empty: the coder runs offline and would invent the format. Capture a real sample with your own permissions (run the tool, foreman prod log/sql/http) and add it to inputs, or add an input with sample_unavailable and the reason; list what you did not verify in assumptions (see the skill's section on external inputs)")
	}
	return out
}

// Wiring is the project's [draft] config (D-305): module path prefixes of the
// production wiring and of the input packages that need wiring to take effect.
type Wiring struct {
	Modules []string
	Inputs  []string
}

// missing is the warning when current has an input module and no wiring one.
func (w Wiring) missing(d model.Draft) string {
	if len(w.Modules) == 0 || len(w.Inputs) == 0 {
		return ""
	}
	input := ""
	for _, r := range d.Spec.Current {
		if underAny(r.Module, w.Modules) {
			return ""
		}
		if input == "" && underAny(r.Module, w.Inputs) {
			input = r.Module
		}
	}
	if input == "" {
		return ""
	}
	return fmt.Sprintf("spec.current has %s but no production wiring module (%s): a new input there changes nothing in production until it is wired. Include the wiring module in current, name the wiring file in change, and add an outcome item that tests the wiring", input, strings.Join(w.Modules, ", "))
}

// underAny is whether the module is one of the prefixes or below one (whole
// path segments).
func underAny(module string, prefixes []string) bool {
	m := strings.Trim(module, "/")
	for _, p := range prefixes {
		p = strings.Trim(p, "/")
		if m == p || strings.HasPrefix(m, p+"/") {
			return true
		}
	}
	return false
}

// ReqIDPrefixProblem is why the served projects names do not accept the req_id,
// or "": the inbox's prefix rule without the database.
func ReqIDPrefixProblem(id string, names []string) string {
	if _, ok := ResolveIn(names)(id); ok {
		return ""
	}
	return reqIDPrefixMessage(id, names)
}

func reqIDPrefixMessage(id string, names []string) string {
	if len(names) == 1 {
		return fmt.Sprintf("req_id: %q must start with %q", id, "R-"+names[0]+"-")
	}
	return fmt.Sprintf("req_id: %q must be R-<project>-<n>, <project> one of %s", id, strings.Join(names, ", "))
}

// ResolveIn is the Resolve function of a foreman that serves names: a
// requirement id belongs to its <project> when that is served; an id without
// one belongs to the only project, if there is just one.
func ResolveIn(names []string) func(string) (string, bool) {
	return func(id string) (string, bool) {
		p := model.ProjectOf(id)
		if p == "" && len(names) == 1 {
			return names[0], true
		}
		for _, n := range names {
			if n == p && p != "" {
				return p, true
			}
		}
		return "", false
	}
}
