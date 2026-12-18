package bpexec

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// namedIn reports whether text names the requirement id: by its full id or by
// the short form R-<number> its trailing number gives (a coder writes R-299 for
// R-optdesk-299). A longer id or word around it (R-pre-extra, SR-pre) is no match.
func namedIn(text, id string) bool {
	forms := []string{regexp.QuoteMeta(id)}
	if i := strings.LastIndexByte(id, '-'); i >= 0 && i+1 < len(id) && strings.Trim(id[i+1:], "0123456789") == "" {
		forms = append(forms, "R-"+id[i+1:])
	}
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9-])(?:` + strings.Join(forms, "|") + `)(?:$|[^A-Za-z0-9-])`).MatchString(text)
}

// resumeStalePrereq is the self-heal of D-512: a coder that handed off a spec
// conflict naming a prerequisite that is in fact merged (the commit subject is
// the requirement title, so the id is not in `git log`, and the coder reads that
// as "not merged") is continued by foreman itself, once, with guidance that says
// where the prerequisite is. The guidance text is the guard: when it is already
// the requirement's guidance the owner decides. Best effort: a failure leaves
// the hand-off for the owner, which is correct on its own.
func (e *Exec) resumeStalePrereq(ctx context.Context, reqID, detail string) {
	var named []rows.Prereq
	var current string
	err := e.DB.Read(ctx, func(tx *sql.Tx) error {
		all, err := rows.MergedPrereqs(ctx, tx, reqID)
		for _, p := range all {
			if namedIn(detail, p.ID) {
				named = append(named, p)
			}
		}
		if err == nil {
			err = tx.QueryRowContext(ctx, `SELECT COALESCE(guidance, '') FROM requirements WHERE id = ?`, reqID).Scan(&current)
		}
		return err
	})
	if err != nil || len(named) == 0 {
		return
	}
	var sb strings.Builder
	for _, p := range named {
		fmt.Fprintf(&sb, "Prerequisite %s is already merged on the default branch", p.ID)
		if p.SHA != "" {
			fmt.Fprintf(&sb, " as commit %s (check: git merge-base --is-ancestor %s HEAD)", p.SHA, p.SHA)
		}
		fmt.Fprintf(&sb, "; its commit message ends with \"Requirement %s\" (git log --grep='Requirement %s'), and its subject is the requirement title, not the id. ", p.ID, p.ID)
	}
	sb.WriteString("Your earlier report that it is missing from the history was wrong: continue the work on this branch. Report spec_conflict again only for a different conflict.")
	// The stored guidance is redacted and may be cut with an ellipsis: compare its head.
	if cur := strings.TrimSuffix(strings.TrimSpace(current), "…"); cur != "" && strings.HasPrefix(sb.String(), cur) {
		return
	}
	_, _ = e.Life.Continue(lifecycle.WithGuidance(ctx, sb.String()), reqID)
}
