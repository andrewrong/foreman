package session

import (
	"os"
	"path/filepath"
)

// StageSuffix names the sibling directory a clone destined for a path is made in.
const StageSuffix = ".partial"

// BeginStage prepares making a directory at path in one piece (D-600): it removes
// what an earlier, crashed attempt left under path+StageSuffix, creates the parent
// and returns that staging path. The caller builds the whole directory there and
// ends with finish: nil renames it to path, an error removes it and is returned
// as is. A directory at path therefore exists only when it was made completely.
func BeginStage(path string) (stage string, finish func(err error) error, err error) {
	stage = path + StageSuffix
	if err := os.RemoveAll(stage); err != nil {
		return "", nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", nil, err
	}
	return stage, func(err error) error {
		if err == nil {
			err = os.Rename(stage, path)
		}
		if err != nil {
			_ = os.RemoveAll(stage)
		}
		return err
	}, nil
}
