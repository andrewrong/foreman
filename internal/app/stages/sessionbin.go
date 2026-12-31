package stages

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"github.com/andrewrong/foreman/internal/sandbox/launch"
	"github.com/andrewrong/foreman/internal/workspace/leaks"
)

// SessionBinDir is the directory of a run that holds the executables foreman
// gives the session: foreman, found by bare name (D-342), and the gitleaks of
// its git hooks (D-704).
const SessionBinDir = "bin"

// sessionPath is the PATH of a session: a private bin directory of the run
// that holds only those, so `foreman prod` resolves (D-341) without exposing
// the other binaries next to the executable (D-342), then the configured PATH.
// The directory is inside RunTmp, which the session can read and exec even when
// the executable's own directory is not readable to it. Only the session gets
// it; git and the checks keep Policy.Path. Best effort: when the link cannot be
// made the session keeps the configured PATH and foreman prod is unavailable.
func (s Session) sessionPath(ctx context.Context, runDir string) string {
	dir, err := s.sessionBin(ctx, runDir)
	if err != nil {
		return s.Policy.Path
	}
	if s.Policy.Path == "" {
		return dir
	}
	return dir + ":" + s.Policy.Path
}

// sessionBin fills <runDir>/bin. Without an installed gitleaks, or with the
// scan waived, the hooks say that it did not run.
func (s Session) sessionBin(ctx context.Context, runDir string) (string, error) {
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
	if err := place(exe, filepath.Join(dir, "foreman")); err != nil {
		return dir, err
	}
	scanner := filepath.Join(dir, leaks.SessionName)
	_ = os.Remove(scanner)
	if !s.SecretScanWaived {
		if bin, err := leaks.Binary(ctx); err == nil {
			_ = place(bin, scanner)
		}
	}
	return dir, nil
}

// place puts the executable src at dst: a hard link, or a copy when the link
// is not possible (another file system). A symlink would point back into a
// directory the sandbox may hide.
func place(src, dst string) error {
	_ = os.Remove(dst)
	if err := os.Link(src, dst); err == nil {
		return nil
	}
	return copyExe(src, dst)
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
