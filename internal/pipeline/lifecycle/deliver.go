package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/spec/model"
	"github.com/andrewrong/foreman/internal/spec/validate"
)

// draftFile is a draft file of the inbox, under its file name.
type draftFile struct {
	name  string
	draft model.Draft
}

// draftsIn are the decodable drafts in dir: the inbox's waiting ones, or the
// accepted ones in its done/.
func draftsIn(dir string) ([]draftFile, error) {
	files, raws, err := readInbox(dir)
	if err != nil {
		return nil, err
	}
	var out []draftFile
	for _, name := range files {
		if d, err := validate.DecodeDraft(raws[name]); err == nil {
			out = append(out, draftFile{name, d})
		}
	}
	return out, nil
}

// Deliver puts the draft raw of requirement reqID into home's inbox as
// <reqID>.json (D-372) and returns that path. The file appears whole (it is
// written under a dot-name the inbox ignores) and never replaces another: the
// exclusive link is the claim on the id. A reqID already pending is refused.
// Whether the id is used is the caller's check (CheckDraft).
func Deliver(home, reqID string, raw []byte) (string, error) {
	if reqID != filepath.Base(reqID) || strings.HasPrefix(reqID, ".") {
		return "", fmt.Errorf("req_id %q cannot be used as a file name", reqID)
	}
	if len(raw) > InboxMaxBytes {
		return "", fmt.Errorf("the draft is %d bytes, the inbox reads at most %d bytes", len(raw), InboxMaxBytes)
	}
	pendingErr := func(name string) error {
		return fmt.Errorf("req_id %q is already pending in the inbox (%s): nothing was delivered", reqID, name)
	}
	pending, err := draftsIn(InboxDir(home))
	if err != nil {
		return "", err
	}
	for _, p := range pending {
		if p.draft.ReqID == reqID {
			return "", pendingErr(p.name)
		}
	}
	// Not MkdirAll: a home that does not exist is a wrong FOREMAN_HOME, and
	// nothing would ever read what was delivered there.
	dir := InboxDir(home)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	tmp, err := os.CreateTemp(dir, ".submit-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", err
	}
	name := reqID + ".json"
	target := filepath.Join(dir, name)
	if err := os.Link(tmp.Name(), target); errors.Is(err, os.ErrExist) {
		return "", pendingErr(name)
	} else if err != nil {
		return "", err
	}
	return target, nil
}
