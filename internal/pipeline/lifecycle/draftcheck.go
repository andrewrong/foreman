package lifecycle

import (
	"context"
	"fmt"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// CheckDraft is every problem the inbox would reject the draft file for, in
// the order the inbox lists them (`foreman draft check`). It is the inbox's own
// judgement and only reads: the Drafts may sit on a read-only database.
func (dr *Drafts) CheckDraft(ctx context.Context, raw []byte) []string {
	problems, _, _ := dr.judgeDraft(ctx, raw)
	return problems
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
