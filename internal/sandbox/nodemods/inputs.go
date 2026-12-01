// Package nodemods shares one pnpm install of a project's node_modules between
// Runs (D-180). The warm-up installs once and keeps the resulting node_modules
// trees of the whole workspace, in their relative positions, as a unit inside
// the warm cache version; a Run whose dependency inputs are unchanged gets
// top-level symlinks into that unit instead of a copy and skips its install.
// Nothing here may fail a Run: every problem means "no link, ordinary install".
package nodemods

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"syscall"
)

// DepFileMax bounds one input file read from a checkout (a session plants it).
const DepFileMax = 16 << 20

// ReadInput reads the file rel of repo without following any link, at most
// DepFileMax bytes. present is false when it does not exist; err when it
// exists but is a link, not a regular file, too big or unreadable.
func ReadInput(repo, rel string) (data []byte, present bool, err error) {
	cur := repo
	parts := strings.Split(filepath.ToSlash(path.Clean(rel)), "/")
	for i, p := range parts {
		cur = filepath.Join(cur, p)
		fi, e := os.Lstat(cur)
		if os.IsNotExist(e) {
			return nil, false, nil
		}
		if e != nil {
			return nil, true, e
		}
		if fi.Mode()&os.ModeSymlink != 0 || (i < len(parts)-1) != fi.IsDir() || (i == len(parts)-1 && !fi.Mode().IsRegular()) {
			return nil, true, syscall.EINVAL
		}
	}
	f, err := os.OpenFile(cur, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, true, err
	}
	defer f.Close()
	data, err = io.ReadAll(io.LimitReader(f, DepFileMax+1))
	if err == nil && len(data) > DepFileMax {
		err = syscall.EFBIG
	}
	return data, true, err
}

// HashInputs hashes files (repo-relative); an absent file counts as absent.
// ok is false when one cannot be read safely; found says whether any exists.
func HashInputs(repo string, files []string) (sum string, found, ok bool) {
	h := sha256.New()
	for _, f := range files {
		b, present, err := ReadInput(repo, f)
		if err != nil {
			return "", false, false
		}
		found = found || present
		c := sha256.Sum256(b)
		h.Write([]byte(f + "\x00"))
		if present {
			h.Write(c[:])
		}
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil)), found, true
}
