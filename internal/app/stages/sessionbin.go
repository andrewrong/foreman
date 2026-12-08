package stages

import (
	"io"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
)

// SessionBinDir is the directory of a run that holds the one executable the
// session finds by bare name: foreman (D-342).
const SessionBinDir = "bin"

// sessionPath is the PATH of a session: a private bin directory of the run
// that holds only foreman, so `foreman prod` resolves (D-341) without exposing
// the other binaries next to the executable (D-342), then the configured PATH.
// The directory is inside RunTmp, which the session can read and exec even when
// the executable's own directory is not readable to it. Only the session gets
// it; git and the checks keep Policy.Path. Best effort: when the link cannot be
// made the session keeps the configured PATH and foreman prod is unavailable.
func (s Session) sessionPath(runDir string) string {
	dir, err := s.sessionBin(runDir)
	if err != nil {
		return s.Policy.Path
	}
	if s.Policy.Path == "" {
		return dir
	}
	return dir + ":" + s.Policy.Path
}

// sessionBin makes <runDir>/bin/foreman: a hard link to the executable, or a
// copy when the link is not possible (another file system). A symlink would
// point back into a directory the sandbox may hide.
func (s Session) sessionBin(runDir string) (string, error) {
	exe := s.Exe
	if exe == "" {
		var err error
		if exe, err = launch.SelfExe(); err != nil {
			return "", err
		}
	}
	dir := filepath.Join(runDir, SessionBinDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, "foreman")
	_ = os.Remove(dst)
	if err := os.Link(exe, dst); err == nil {
		return dir, nil
	}
	return dir, copyExe(exe, dst)
}

func copyExe(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o700)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}
