package draft

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
)

// AttachRoot is where the files a requirement carries (the design source and
// screenshots, D-524) are kept, one directory per requirement.
func AttachRoot(home string) string { return filepath.Join(home, "attach") }

// DeliverWithFiles is Deliver plus the files that belong to the draft: they
// are written whole under a dot-name first, the draft is delivered (which
// claims the id and may refuse it), and only then does the directory take its
// place as attach/<reqID>, so a refused submit never touches files already
// stored. files maps a file name to its bytes; names are single path elements.
func DeliverWithFiles(home, reqID string, raw []byte, files map[string][]byte) (string, error) {
	if len(files) == 0 {
		return lifecycle.Deliver(home, reqID, raw)
	}
	root := AttachRoot(home)
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	stage, err := os.MkdirTemp(root, ".stage-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(stage)
	for name, b := range files {
		if name != filepath.Base(name) {
			return "", errors.New("attachment name " + name + " is not a plain file name")
		}
		if err := os.WriteFile(filepath.Join(stage, name), b, 0o600); err != nil {
			return "", err
		}
	}
	path, err := lifecycle.Deliver(home, reqID, raw)
	if err != nil {
		return "", err
	}
	final := filepath.Join(root, reqID)
	if err := os.RemoveAll(final); err != nil { // leftovers of an earlier attempt that never reached the inbox
		return "", err
	}
	if err := os.Rename(stage, final); err != nil {
		return "", err
	}
	return path, nil
}
