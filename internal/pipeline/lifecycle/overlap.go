package lifecycle

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/bpapply"
	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// otherWork is an unfinished requirement and the modules it changes.
type otherWork struct {
	modules []string
	pending bool // still in the inbox
}

// OverlapWarnings are `foreman draft check`'s advisories (D-372) for a draft
// whose modules overlap those of an unfinished requirement of its project (not
// merged, not dropped, or still pending in the inbox) that its `after` does not
// name. Without a database only the inbox is looked at. One warning per
// requirement, in id order; on an error the warnings found so far are kept.
func (dr *Drafts) OverlapWarnings(ctx context.Context, raw []byte) ([]string, error) {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return nil, nil // CheckDraft reports it
	}
	project, ok := dr.d.Resolve(d.ReqID)
	if !ok {
		return nil, nil
	}
	after := model.AfterIDs(d.After)
	relevant := func(id string) bool {
		p, ok := dr.d.Resolve(id)
		return ok && p == project && id != d.ReqID && !slices.Contains(after, id)
	}
	others := map[string]otherWork{}
	pending, err := draftsIn(InboxDir(dr.d.Home))
	for _, p := range pending {
		if relevant(p.draft.ReqID) {
			others[p.draft.ReqID] = otherWork{draftModules(p.draft), true}
		}
	}
	if err == nil && dr.d.DB != nil {
		err = dr.d.DB.Read(ctx, func(tx *sql.Tx) error { return openWork(ctx, tx, relevant, others) })
	}
	if err == nil {
		err = addAcceptedTouches(dr.d.Home, others)
	}
	mine := draftModules(d)
	var out []string
	for _, id := range slices.Sorted(maps.Keys(others)) {
		o := others[id]
		shared := slices.DeleteFunc(slices.Clone(mine), func(m string) bool {
			return !slices.ContainsFunc(o.modules, func(n string) bool {
				return underAny(m, []string{n}) || underAny(n, []string{m})
			})
		})
		if len(shared) == 0 {
			continue
		}
		state, advice := "not merged yet", fmt.Sprintf("add {\"req\": %q} to after", id)
		if o.pending {
			state, advice = "pending in the inbox", fmt.Sprintf("wait until it is accepted (inbox/done/), then add {\"req\": %q} to after", id)
		}
		out = append(out, fmt.Sprintf("module overlap with %s (%s) on %s, and after does not name it: %s so the two are built in order", id, state, strings.Join(shared, ", "), advice))
	}
	return out, err
}

// openWork adds to others the relevant requirements that are submitted and
// neither merged nor dropped.
func openWork(ctx context.Context, tx *sql.Tx, relevant func(string) bool, others map[string]otherWork) error {
	specs, err := column(ctx, tx, `SELECT json_object('id', id, 'spec', json(spec)) FROM requirements WHERE status = 'submitted'`)
	if err != nil {
		return err
	}
	for _, raw := range specs {
		var r struct {
			ID   string     `json:"id"`
			Spec model.Spec `json:"spec"`
		}
		if err := json.Unmarshal([]byte(raw), &r); err != nil {
			return err
		}
		if !relevant(r.ID) {
			continue
		}
		state, err := bpapply.PrereqState(ctx, tx, r.ID)
		if err != nil {
			return err
		}
		if state != bpapply.PrereqOpen {
			delete(others, r.ID) // its file may not have left the inbox yet
			continue
		}
		others[r.ID] = otherWork{modules: modules(r.Spec.Current, nil)}
	}
	return nil
}

// addAcceptedTouches adds the single_step.touches of the accepted drafts in
// inbox/done/ to the stored requirements in others: the database does not keep
// them, and they are the only name of a module that does not exist yet.
func addAcceptedTouches(home string, others map[string]otherWork) error {
	done, err := draftsIn(filepath.Join(InboxDir(home), "done"))
	if err != nil {
		return err
	}
	for _, f := range done {
		if o, ok := others[f.draft.ReqID]; ok && !o.pending {
			o.modules = modules(nil, append(o.modules, touches(f.draft)...))
			others[f.draft.ReqID] = o
		}
	}
	return nil
}

// column is the single column of a query's rows.
func column(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func touches(d model.Draft) []string {
	if d.SingleStep == nil {
		return nil
	}
	return d.SingleStep.Touches
}

func draftModules(d model.Draft) []string {
	var current []model.Ref
	var touched []string
	for _, b := range d.Bodies() {
		current = append(current, b.Spec.Current...)
		touched = append(touched, touches(b)...)
	}
	return modules(current, touched)
}

// modules are the distinct module paths of spec.current and a step's touches.
func modules(current []model.Ref, touches []string) []string {
	all := slices.Clone(touches)
	for _, r := range current {
		all = append(all, r.Module)
	}
	for i, m := range all {
		all[i] = strings.Trim(strings.TrimPrefix(m, "./"), "/")
	}
	slices.Sort(all)
	return slices.DeleteFunc(slices.Compact(all), func(m string) bool { return m == "" || m == "." })
}
