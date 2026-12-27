package lifecycle

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

const (
	// SuggestedBundleParts is the most parts a bundle should have (D-638);
	// validate.MaxBundleParts is the hard limit.
	SuggestedBundleParts = 4
	// separateReason starts the assumptions entry that says why a chained
	// draft is filed on its own (D-638).
	separateReason = "独立提交："
)

// BundleWarnings are `foreman draft check`'s advisories (D-638) for a plain
// draft whose `after` names a requirement of its project that has not started
// coding (or is still pending in the inbox): the two could be one bundle. An
// assumptions entry "独立提交：<reason>" silences them. Without a database only
// the inbox is looked at.
func (dr *Drafts) BundleWarnings(ctx context.Context, raw []byte) ([]string, error) {
	d, err := validate.DecodeDraft(raw)
	if err != nil || d.Parts != nil || slices.ContainsFunc(d.Assumptions, givesReason) {
		return nil, nil
	}
	project, ok := dr.d.Resolve(d.ReqID)
	if !ok {
		return nil, nil
	}
	files, err := draftsIn(InboxDir(dr.d.Home))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range model.AfterIDs(d.After) {
		if p, ok := dr.d.Resolve(id); !ok || p != project || id == d.ReqID {
			continue
		}
		pending := slices.ContainsFunc(files, func(f draftFile) bool { return f.draft.ReqID == id })
		unstarted, err := dr.unstarted(ctx, id, pending)
		if err != nil {
			return out, err
		}
		if unstarted {
			out = append(out, fmt.Sprintf("after names %s, which has not started coding: the two could be one bundle (parts: one branch, one merge). If they are separate on purpose, say why in an assumptions entry \"%s<reason>\"", id, separateReason))
		}
	}
	return out, nil
}

func givesReason(assumption string) bool {
	reason, ok := strings.CutPrefix(strings.TrimSpace(assumption), separateReason)
	return ok && strings.TrimSpace(reason) != ""
}

// unstarted is whether no coder has run for the requirement id: it is submitted
// and open without a coder Run, or only pending in the inbox.
func (dr *Drafts) unstarted(ctx context.Context, id string, pending bool) (bool, error) {
	if dr.d.DB == nil {
		return pending, nil
	}
	var unstarted bool
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		state, err := bpapply.PrereqState(ctx, tx, id)
		if err != nil {
			return err
		}
		switch state {
		case bpapply.PrereqMissing:
			unstarted = pending
		case bpapply.PrereqOpen:
			return tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT 1 FROM runs WHERE req_id = ? AND role = 'coder')`, id).Scan(&unstarted)
		}
		return nil
	})
	return unstarted, err
}
