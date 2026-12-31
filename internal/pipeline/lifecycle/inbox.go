package lifecycle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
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
	files, raws, err := readInbox(dir)
	if err != nil {
		return false, fmt.Errorf("inbox: %w", err)
	}
	handled := false
	var firstErr error
	// Read the candidates first: a draft may list a prerequisite that sits
	// later in the same pass, so they are processed prerequisites first (D-188).
	afterOf, idOf := map[string][]string{}, map[string]string{}
	for _, name := range files {
		if d, err := validate.DecodeDraft(raws[name]); err == nil {
			afterOf[name], idOf[name] = model.AfterIDs(d.After), d.ReqID
		}
	}
	ordered, stuck := orderInbox(files, afterOf, idOf)
	for _, name := range ordered {
		path := filepath.Join(dir, name)
		problems, req, steps, _ := dr.judgeDraftNotes(ctx, raws[name])
		if dr.d.Files != nil && len(problems) == 0 {
			problems = dr.d.Files(raws[name], true)
		}
		if len(problems) == 0 {
			if err := dr.store(ctx, req, steps); err != nil {
				// A write failure is the daemon's, not the draft's: keep the file.
				if firstErr == nil {
					firstErr = fmt.Errorf("inbox: submit %s: %w", name, err)
				}
				continue
			}
			err = dr.moveInbox(path, "done", dr.inboxName(path, "done"), "")
		} else {
			err = dr.rejectInbox(ctx, path, raws[name], strings.Join(problems, "\n")+"\n")
		}
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("inbox: %s: %w", name, err)
		}
		handled = true
	}
	for _, name := range stuck {
		err := dr.rejectInbox(ctx, filepath.Join(dir, name), raws[name], "after: the prerequisites of this draft form a cycle with other drafts, or depend on one\n")
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("inbox: %s: %w", name, err)
		}
		handled = true
	}
	return handled, firstErr
}

// readInbox returns the drafts waiting in dir, in name order, with their
// contents: what the inbox processes. A missing directory holds none.
func readInbox(dir string) ([]string, map[string][]byte, error) {
	entries, err := os.ReadDir(dir) // sorted by name
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var files []string
	raws := map[string][]byte{}
	for _, e := range entries {
		name := e.Name()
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
	}
	return files, raws, nil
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

// judgeDraftNotes returns every problem of the draft; with none it also
// returns the Requirement and steps to store, and the checks it had to skip
// (D-309). The file's own rules are validate.Draft's; the req_id's prefix and
// whether it is taken need the database. The check environment is asked only
// for a draft that is otherwise valid.
func (dr *Drafts) judgeDraftNotes(ctx context.Context, raw []byte) ([]string, model.Requirement, []model.Step, string) {
	d, err := validate.DecodeDraft(raw)
	if err != nil {
		return []string{err.Error()}, model.Requirement{}, nil, ""
	}
	problems, req, steps := dr.draftFor(d.ReqID, d)
	if p := dr.reqIDProblem(ctx, d); p != "" {
		problems = append(problems, p)
	}
	problems = append(problems, dr.afterProblems(ctx, d.ReqID, model.AfterIDs(d.After))...)
	note := ""
	if len(problems) == 0 {
		problems, note = dr.programProblems(ctx, d)
	}
	return problems, req, steps, note
}

// reqIDProblem is why a draft may not use the req_id, or "".
func (dr *Drafts) reqIDProblem(ctx context.Context, d model.Draft) string {
	id := d.ReqID
	proj, ok := dr.d.Resolve(id)
	if !ok {
		return reqIDPrefixMessage(id, dr.d.Names())
	}
	if dr.d.Accepting != nil {
		if open, why := dr.d.Accepting(proj); !open {
			return "intake closed: " + why
		}
	}
	used, err := dr.reqIDUsed(ctx, id)
	switch {
	case err != nil:
		return fmt.Sprintf("req_id: cannot check whether %q is used: %v", id, err)
	case used:
		idx, ok, why := dr.Blueprint().RevisablePart(ctx, id)
		if ok && d.Parts != nil {
			if idx+len(d.Parts) > validate.MaxBundleParts { // the finished parts count too
				return fmt.Sprintf("parts: %d finished + %d resubmitted exceed MaxBundleParts (%d)", idx, len(d.Parts), validate.MaxBundleParts)
			}
			return "" // D-593 5: the window resubmits the remaining parts of a handed-back bundle
		}
		if why != "" {
			why = " (" + why + ")"
		}
		return fmt.Sprintf("req_id: %q is already used%s", id, why)
	}
	return ""
}

// store writes an accepted draft: a new requirement, or the remaining parts of
// a bundle that was handed back to the window (D-593 5).
func (dr *Drafts) store(ctx context.Context, req model.Requirement, steps []model.Step) error {
	if used, err := dr.reqIDUsed(ctx, req.ID); err == nil && used {
		return dr.Blueprint().ReviseBundle(ctx, req.ID, req.Spec.Parts)
	}
	return dr.d.Engine.SubmitRequirement(ctx, dr.d.DB, req, steps)
}

func (dr *Drafts) reqIDUsed(ctx context.Context, id string) (bool, error) {
	var n int
	err := dr.d.DB.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM requirements WHERE id = ?`, id).Scan(&n)
	})
	return n > 0, err
}

// rejectInbox moves the draft to inbox/rejected/ with its reasons and tells the
// owner once (D-209). The notice is queued before the move, under the name the
// file will have there, so a crash in between loses nothing and the retry (same
// name, same queue key) does not tell twice.
func (dr *Drafts) rejectInbox(ctx context.Context, path string, raw []byte, reasons string) error {
	name := dr.inboxName(path, "rejected")
	if _, err := dr.d.Engine.QueueOwnerNotice(ctx, dr.d.DB, "intake_rejected", name, rejectNotice(name, raw, reasons)); err != nil {
		return fmt.Errorf("queue notice: %w", err)
	}
	if err := dr.queueRejectOutcome(ctx, name, raw, reasons); err != nil {
		return fmt.Errorf("queue outcome: %w", err)
	}
	if dr.d.Files != nil {
		dr.d.Files(raw, false)
	}
	return dr.moveInbox(path, "rejected", name, reasons)
}

var (
	jsonReqID = regexp.MustCompile(`"req_id"\s*:\s*"([^"\n]{1,80})"`)
	nameReqID = regexp.MustCompile(`R-[A-Za-z0-9_]+-[0-9]+`)
)

// draftReqID is the requirement id a draft names, else the one its file name
// carries, else "".
func draftReqID(name string, raw []byte) string {
	if m := jsonReqID.FindSubmatch(raw); m != nil {
		return string(m[1])
	}
	return nameReqID.FindString(name)
}

// rejectNoticeLines and rejectLineRunes bound how much of the error file the
// owner's message carries.
const (
	rejectNoticeLines = 5
	rejectLineRunes   = 200
)

// rejectNotice is the owner's message (Chinese): the file, the requirement id
// when the draft (or else the file name) gives one, and the first lines of the
// error file.
func rejectNotice(name string, raw []byte, reasons string) string {
	id := draftReqID(name, raw)
	var b strings.Builder
	fmt.Fprintf(&b, "收件箱草稿被拒绝：文件 %s", name)
	if id != "" {
		fmt.Fprintf(&b, "（需求 %s）", id)
	}
	b.WriteString("\n原因：")
	lines := strings.Split(strings.TrimRight(reasons, "\n"), "\n")
	for i, l := range lines {
		if i == rejectNoticeLines {
			fmt.Fprintf(&b, "\n…（共 %d 行，见 inbox/rejected/%s.err.txt）", len(lines), name)
			break
		}
		if r := []rune(l); len(r) > rejectLineRunes {
			l = string(r[:rejectLineRunes]) + "…"
		}
		b.WriteString("\n" + l)
	}
	return b.String()
}

// inboxName is the name the file gets in inbox/<sub>/: its own, or, when that is
// taken, with the clock's time appended.
func (dr *Drafts) inboxName(path, sub string) string {
	name := filepath.Base(path)
	if _, err := os.Lstat(filepath.Join(InboxDir(dr.d.Home), sub, name)); err == nil {
		name = fmt.Sprintf("%s.%d", name, dr.d.Clock.Now().UnixNano())
	}
	return name
}

// moveInbox moves the file into inbox/<sub>/ as name (see inboxName) and, for a
// rejection, writes the reasons beside it first, so a crash in between never
// leaves a rejected file without them.
func (dr *Drafts) moveInbox(path, sub, name, reasons string) error {
	dest := filepath.Join(InboxDir(dr.d.Home), sub)
	if err := os.MkdirAll(dest, 0o700); err != nil {
		return err
	}
	target := filepath.Join(dest, name)
	if reasons != "" {
		if err := os.WriteFile(target+".err.txt", []byte(reasons), 0o600); err != nil {
			return err
		}
	}
	return os.Rename(path, target)
}
