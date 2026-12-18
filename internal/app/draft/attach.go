package draft

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
)

// AttachRoot is where the daemon keeps the files a requirement carries (the
// design source and screenshots, D-524), one directory per requirement.
func AttachRoot(home string) string { return filepath.Join(home, "attach") }

// StageDir is where `draft submit` leaves the files of the draft for req_id
// reqID before the draft itself appears in the inbox (D-526). The dot name is
// ignored by the inbox scan; a window can write the inbox and nothing else.
func StageDir(home, reqID string) string {
	return filepath.Join(lifecycle.InboxDir(home), ".attach-"+reqID)
}

// DeliverWithFiles is Deliver plus the files that belong to the draft. A
// requirement window can write the inbox and nothing else under the home
// (D-526), so the files are staged inside it: written whole in a dot-named
// directory, renamed to StageDir(reqID) and only then is the draft
// delivered, so the daemon never sees a draft whose files are half-written. The
// daemon checks the files again and moves them to attach/<reqID> when it
// accepts the draft, or removes them when it rejects it. files maps a file name
// to its bytes; names are single path elements.
func DeliverWithFiles(home, reqID string, raw []byte, files map[string][]byte) (string, error) {
	if len(files) == 0 {
		return lifecycle.Deliver(home, reqID, raw)
	}
	if reqID != filepath.Base(reqID) || strings.HasPrefix(reqID, ".") {
		return "", fmt.Errorf("req_id %q cannot be used as a file name", reqID)
	}
	inbox := lifecycle.InboxDir(home)
	// Not MkdirAll: a home that does not exist is a wrong FOREMAN_HOME (as in Deliver).
	if err := os.Mkdir(inbox, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	tmp, err := os.MkdirTemp(inbox, ".stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for name, b := range files {
		if name != filepath.Base(name) {
			return "", errors.New("attachment name " + name + " is not a plain file name")
		}
		if err := os.WriteFile(filepath.Join(tmp, name), b, 0o600); err != nil {
			return "", err
		}
	}
	stage := StageDir(home, reqID)
	// Renaming onto a directory that has files fails: another submit of this id
	// (or a crashed one) owns it, and its files are left alone.
	if err := os.Rename(tmp, stage); err != nil {
		return "", fmt.Errorf("req_id %q already has staged files in the inbox (%s); if no draft of it is pending, remove that directory: %w", reqID, filepath.Base(stage), err)
	}
	path, err := lifecycle.Deliver(home, reqID, raw)
	if err != nil {
		os.RemoveAll(stage)
		return "", err
	}
	return path, nil
}
