package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// InboxMaxBytes is the largest draft the inbox reads (D-092); a bigger file is
// ignored and left where it is.
const InboxMaxBytes = 256 << 10

// InboxDir is the owner's submit directory (D-092): FOREMAN_HOME/inbox. The
// sandbox can neither read nor write it (the composition root lists it in the
// session policy's deny-write set, and the home as a whole is unreadable).
func InboxDir(home string) string { return filepath.Join(home, "inbox") }

// Inbox processes every draft in the inbox once (D-092), at the start of each
// Tick: a valid draft
// becomes a submitted Requirement (size s: the one build step of the fast
// lane, the integrate step follows from DT-2; otherwise no steps and
// hold=replan through state-machine H01, the planner's job), and the file moves to inbox/done/; an invalid one moves
// to inbox/rejected/ with a same-name .err.txt listing every problem. It
// reports whether it handled any file. Symbolic links, non-regular files, dot
// files and files over InboxMaxBytes are ignored. Rows are written only
// through the state package (C-01).
func (dr *Drafts) Inbox(ctx context.Context) (bool, error) {
	dir := InboxDir(dr.d.Home)
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("inbox: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	handled := false
	var firstErr error
	// Read the candidates first: a draft may list a prerequisite that sits
	// later in the same pass, so they are processed prerequisites first (D-188).
	raws, afterOf, idOf := map[string][]byte{}, map[string][]string{}, map[string]string{}
	var files []string
	for _, name := range names {
		path := filepath.Join(dir, name)
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > InboxMaxBytes || strings.HasPrefix(name, ".") {
			continue
		}
		raw, err := readLimited(path)
		if err != nil {
			continue
		}
		files, raws[name] = append(files, name), raw
		if d, err := validate.DecodeDraft(raw); err == nil {
			afterOf[name], idOf[name] = model.AfterIDs(d.After), d.ReqID
		}
	}
	ordered, stuck := orderInbox(files, afterOf, idOf)
	batch := map[string][]string{}
	for _, name := range ordered {
		path := filepath.Join(dir, name)
		problems, req, steps := dr.judgeDraft(ctx, raws[name], batch)
		if len(problems) == 0 {
			if err := dr.d.Engine.SubmitRequirement(ctx, dr.d.DB, req, steps); err != nil {
				// A write failure is the daemon's, not the draft's: keep the file.
				if firstErr == nil {
					firstErr = fmt.Errorf("inbox: submit %s: %w", name, err)
				}
				continue
			}
			err = dr.moveInbox(path, "done", "")
		} else {
			err = dr.moveInbox(path, "rejected", strings.Join(problems, "\n")+"\n")
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("inbox: %s: %w", name, err)
		}
		handled = true
	}
	for _, name := range stuck {
		err := dr.moveInbox(filepath.Join(dir, name), "rejected", "after: the prerequisites of this draft form a cycle with other drafts, or depend on one\n")
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("inbox: %s: %w", name, err)
		}
		handled = true
	}
	return handled, firstErr
}

func readLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, InboxMaxBytes+1))
	if err == nil && len(raw) > InboxMaxBytes {
		err = errors.New("file grew past the limit")
	}
	return raw, err
}

// judgeDraft returns every problem of the draft; with none it also returns
// the Requirement and steps to store. The rules of the file itself are
// validate.Draft's, shared with the intake Runs; the req_id's prefix and
// whether it is taken need the database.
func (dr *Drafts) judgeDraft(ctx context.Context, raw []byte, batch map[string][]string) ([]string, model.Requirement, []model.Step) {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return []string{err.Error()}, model.Requirement{}, nil
	}
	problems, req, steps := validate.Draft(d)
	if p := dr.reqIDProblem(ctx, d.ReqID); p != "" {
		problems = append(problems, p)
	}
	problems = append(problems, dr.afterProblems(ctx, d.ReqID, model.AfterIDs(d.After), batch)...)
	return problems, req, steps
}

// reqIDProblem is why a draft may not use the req_id, or "".
func (dr *Drafts) reqIDProblem(ctx context.Context, id string) string {
	if _, ok := dr.d.Resolve(id); !ok {
		if names := dr.d.Names(); len(names) == 1 {
			return fmt.Sprintf("req_id: %q must start with %q", id, "R-"+names[0]+"-")
		}
		return fmt.Sprintf("req_id: %q must be R-<project>-<n>, <project> one of %s", id, strings.Join(dr.d.Names(), ", "))
	}
	used, err := dr.reqIDUsed(ctx, id)
	switch {
	case err != nil:
		return fmt.Sprintf("req_id: cannot check whether %q is used: %v", id, err)
	case used:
		return fmt.Sprintf("req_id: %q is already used", id)
	}
	return ""
}

func (dr *Drafts) reqIDUsed(ctx context.Context, id string) (bool, error) {
	var n int
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requirements WHERE id = ?`, id).Scan(&n)
	})
	return n > 0, err
}

// moveInbox moves the file into inbox/<sub>/ (a name that is taken gets the
// clock's time appended) and, for a rejection, writes the reasons beside it
// first, so a crash in between never leaves a rejected file without them.
func (dr *Drafts) moveInbox(path, sub, reasons string) error {
	dest := filepath.Join(InboxDir(dr.d.Home), sub)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	name := filepath.Base(path)
	target := filepath.Join(dest, name)
	if _, err := os.Lstat(target); err == nil {
		name = fmt.Sprintf("%s.%d", name, dr.d.Clock.Now().UnixNano())
		target = filepath.Join(dest, name)
	}
	if reasons != "" {
		if err := os.WriteFile(target+".err.txt", []byte(reasons), 0o600); err != nil {
			return err
		}
	}
	return os.Rename(path, target)
}
