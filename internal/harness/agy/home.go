package agy

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
)

// Each call has a HOME of its own (D-711): the CLI stores every conversation
// under its HOME, and one home for all would let a call read what another
// project asked.

// tokenFile is the login of the CLI, under its HOME.
const tokenFile = ".gemini/antigravity-cli/antigravity-oauth-token"

// Not os.TempDir: the sandbox puts a unix socket under the scratch directory,
// and the path of one is bounded (103 bytes on macOS).
const (
	scratchRoot   = "/tmp"
	scratchPrefix = "fm-agy-"
)

// settingFiles are what the CLI is set up with, under its HOME. None holds a
// conversation; each call gets a copy.
func settingFiles() []string {
	const d = ".gemini/antigravity-cli/"
	return []string{d + "settings.json", d + "installation_id", d + "cache/onboarding.json", d + "cache/default_project_id.txt"}
}

// ownHome fills home with what a call needs of the dedicated one: the settings
// and a link to the login, which is not copied. It returns the login's path.
func ownHome(login, home string) (string, error) {
	token := filepath.Join(login, tokenFile)
	if fi, err := os.Lstat(token); err != nil || !fi.Mode().IsRegular() {
		return "", errors.New("agy: 专用 home（window.agy_home）里没有登录文件，没有发送（owner 动作：在该 home 里登录 agy）")
	}
	if err := os.MkdirAll(filepath.Dir(filepath.Join(home, tokenFile)), 0o700); err != nil {
		return "", fmt.Errorf("agy: %w", err)
	}
	for _, name := range settingFiles() {
		from := filepath.Join(login, name)
		if fi, err := os.Lstat(from); errors.Is(err, fs.ErrNotExist) || err == nil && !fi.Mode().IsRegular() {
			continue
		}
		raw, err := os.ReadFile(from)
		if err != nil {
			return "", fmt.Errorf("agy: %w", err)
		}
		to := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
			return "", fmt.Errorf("agy: %w", err)
		}
		if err := os.WriteFile(to, raw, 0o600); err != nil {
			return "", fmt.Errorf("agy: %w", err)
		}
	}
	if err := os.Symlink(token, filepath.Join(home, tokenFile)); err != nil {
		return "", fmt.Errorf("agy: %w", err)
	}
	return token, nil
}

// keepLogin moves a login the CLI wrote in place of the link to token. A write
// through the link needs nothing. A failure leaves the old login, which the
// next call reports if it no longer works.
func keepLogin(renewed, token string) {
	fi, err := os.Lstat(renewed)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() == 0 {
		return
	}
	raw, err := os.ReadFile(renewed)
	if err != nil {
		return
	}
	next, err := os.CreateTemp(filepath.Dir(token), ".login-*") // mode 0600
	if err != nil {
		return
	}
	defer os.Remove(next.Name())
	_, err = next.Write(raw)
	if cerr := next.Close(); err == nil && cerr == nil {
		_ = os.Rename(next.Name(), token)
	}
}

// Tag is the Consult.Tag of the daemon whose home is foremanHome.
func Tag(foremanHome string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(foremanHome)))[:6]
}

// Sweep removes what calls of tag left behind when their daemon died; only for
// the start of one, before any call.
func Sweep(tag string) error {
	left, err := filepath.Glob(filepath.Join(scratchRoot, scratchPrefix+tag+"-*"))
	if err != nil || tag == "" {
		return err
	}
	var all []error
	for _, p := range left {
		fi, err := os.Lstat(p)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) == os.Getuid() {
			all = append(all, os.RemoveAll(p))
		}
	}
	return errors.Join(all...)
}
