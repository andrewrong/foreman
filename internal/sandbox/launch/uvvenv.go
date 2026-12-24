package launch

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/andrewrong/foreman/internal/sandbox/policy"
)

// D-592: a Python project with a uv.lock runs on a venv that is shared, not
// built per Run. The warm-up builds a read-only template venv of the
// third-party packages in the warm version (uv-venv/<root>/<sha256 of
// uv.lock>); a Run whose lock is unchanged points uv at it (no venv, no cache
// farm: nothing is written per Run). A Run whose lock changed gets one clone of
// the template per requirement, outside the session repo, synced once and
// reused while the lock stays.
const (
	uvVenvDir = "uv-venv" // in a warm version: the templates, and the record that this version was looked at
	uvReqDir  = "uv-req"  // in the cache master: uv-req/<session>/<root>-<lock>/{venv,from}
)

// uvRootKey names the project root dir in file names.
func uvRootKey(dir string) string {
	if k := reqKeyName(filepath.Clean(dir)); k != "" {
		return k
	}
	return "_root"
}

// lockSum is the sha256 of root/uv.lock, "" when there is none.
func lockSum(root string) string {
	b, err := os.ReadFile(filepath.Join(root, "uv.lock"))
	if err != nil {
		return ""
	}
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

// uvVenvRecordReadable reports whether the version dir was given its uv
// templates; a version warmed before D-592 is extended in place.
func uvVenvRecordReadable(dir string) bool { return isDir(filepath.Join(dir, uvVenvDir)) }

// uvTemplateRoot reports whether l is a uv project with a lock file.
func uvTemplateRoot(w Warm, l LangWarm) bool {
	return l.Lang == "python" && len(l.Commands) > 0 && len(l.Commands[0]) > 0 && filepath.Base(l.Commands[0][0]) == "uv" && lockSum(filepath.Join(w.Src, l.Dir)) != ""
}

// buildUvTemplates adds the template venv of every uv root to the version root
// (D-592) and leaves the uv-venv record behind. final is where root will be
// read from: the version dir a staging dir is renamed to. A failing template
// is logged only: the Run then falls back to uv's own sync.
func buildUvTemplates(ctx context.Context, w Warm, root, final string, failed []string, log *bytes.Buffer) error {
	top := filepath.Join(root, uvVenvDir)
	if err := os.MkdirAll(top, 0o700); err != nil {
		return err
	}
	var pol policy.Policy
	var cleanup func()
	defer func() {
		if cleanup != nil {
			cleanup()
		}
	}()
	for _, l := range w.Langs {
		if !uvTemplateRoot(w, l) || failedLang(failed, l) {
			continue
		}
		sum := lockSum(filepath.Join(w.Src, l.Dir))
		keyDir := filepath.Join(top, uvRootKey(l.Dir))
		target := filepath.Join(keyDir, sum)
		if isDir(target) {
			continue
		}
		if cleanup == nil {
			var err error
			if pol, cleanup, err = langPolicy(w, root); err != nil {
				fmt.Fprintf(log, "(continuing: uv template: %v)\n", err)
				cleanup = nil
				return nil
			}
			pol = pol.ForVenvBuild(top) // the templates are the one more directory the warm-up writes
		}
		tmp := filepath.Join(keyDir, ".new-"+sum)
		removeAllWritable(tmp)
		if err := os.MkdirAll(keyDir, 0o700); err != nil {
			return err
		}
		t := l
		t.Commands = [][]string{
			{l.Commands[0][0], "venv", "--relocatable", tmp},
			{l.Commands[0][0], "sync", "--frozen", "--no-install-project", "--compile-bytecode"},
		}
		t.ExtraEnv = map[string]string{"UV_PROJECT_ENVIRONMENT": tmp}
		for k, v := range l.ExtraEnv {
			t.ExtraEnv[k] = v
		}
		err := runLangCommands(ctx, w, pol, t, log)
		if err == nil {
			err = relocateVenv(tmp, root, final)
		}
		if err == nil {
			err = os.Rename(tmp, target)
		}
		if err != nil {
			fmt.Fprintf(log, "(continuing: uv template of %q: %v)\n", l.Dir, err)
			removeAllWritable(tmp)
			continue
		}
		setWritable(target, false)
	}
	return nil
}

// relocateVenv rewrites the paths a venv built under from so that it can be
// read under to: the links in bin/ and pyvenv.cfg point into the python
// install dir of the staging version.
func relocateVenv(venv, from, to string) error {
	if from == to {
		return nil
	}
	sep := string(filepath.Separator)
	es, err := os.ReadDir(filepath.Join(venv, "bin"))
	if err != nil {
		return err
	}
	for _, e := range es {
		p := filepath.Join(venv, "bin", e.Name())
		if tgt, err := os.Readlink(p); err == nil && strings.HasPrefix(tgt, from+sep) {
			if err := os.Remove(p); err != nil {
				return err
			}
			if err := os.Symlink(to+strings.TrimPrefix(tgt, from), p); err != nil {
				return err
			}
		}
	}
	cfg := filepath.Join(venv, "pyvenv.cfg")
	b, err := os.ReadFile(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(cfg, bytes.ReplaceAll(b, []byte(from+sep), []byte(to+sep)), 0o644)
}

// setWritable gives every directory and file below dir (links excepted) owner
// write, or takes write from all of them.
func setWritable(dir string, on bool) {
	var dirs []string
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return nil
		}
		switch {
		case on:
			_ = os.Chmod(p, fi.Mode().Perm()|0o200)
		case d.IsDir():
			dirs = append(dirs, p) // directories last: a read-only one cannot be entered
		default:
			_ = os.Chmod(p, fi.Mode().Perm()&^0o222)
		}
		return nil
	})
	slices.Reverse(dirs)
	for _, p := range dirs {
		if fi, err := os.Stat(p); err == nil {
			_ = os.Chmod(p, fi.Mode().Perm()&^0o222)
		}
	}
}

// uvEnv returns what the Run needs to use the project's venv without making
// one (D-592): the environment additions and pol, which may read the
// requirement's venv. Nothing when there is no lease, no uv.lock or no
// template: the Run then starts as it would without this cache.
func (l Launcher) uvEnv(ctx context.Context, pol policy.Policy, lease *Lease, io IO) (policy.Policy, []string) {
	if lease == nil {
		return pol, nil
	}
	root, err := workDir(pol.SessionRepo(), io.Dir)
	if err != nil {
		return pol, nil
	}
	sum := lockSum(root)
	if sum == "" {
		return pol, nil
	}
	key := uvRootKey(io.Dir)
	venv := filepath.Join(lease.Dir, uvVenvDir, key, sum)
	if !isDir(venv) {
		tpl := newestTemplate(filepath.Join(lease.Dir, uvVenvDir, key))
		if tpl == "" {
			return pol, nil
		}
		var rerr error
		if venv, rerr = l.reqVenv(ctx, pol, lease, tpl, sum, key, io.Dir); rerr != nil {
			slog.Warn("requirement venv not made: the run starts without one", "root", io.Dir, "err", rerr)
			return pol, nil
		}
		pol = pol.WithReadDir(filepath.Dir(venv))
	}
	path := root
	if isDir(filepath.Join(root, "src")) {
		path = filepath.Join(root, "src")
	}
	env := []string{"UV_PROJECT_ENVIRONMENT=" + venv, "UV_NO_SYNC=1"}
	if _, own := io.ExtraEnv["PYTHONPATH"]; !own {
		env = append(env, "PYTHONPATH="+path)
	}
	return pol, env
}

// newestTemplate is the most recently built template below dir, "" if none.
func newestTemplate(dir string) string {
	es, _ := os.ReadDir(dir)
	best, bestT := "", int64(-1)
	for _, e := range es {
		if fi, err := e.Info(); err == nil && e.IsDir() && !strings.HasPrefix(e.Name(), ".") && fi.ModTime().UnixNano() > bestT {
			best, bestT = filepath.Join(dir, e.Name()), fi.ModTime().UnixNano()
		}
	}
	return best
}

// reqVenv returns the venv of the requirement of pol's session for the lock
// sum: a clone of template tpl, made once and synced to the lock inside the
// sandbox. It is kept while the lock and the warm version it links its python
// into stay; another lock of the same root replaces it. Concurrent Runs wait
// for the one that makes it.
func (l Launcher) reqVenv(ctx context.Context, pol policy.Policy, lease *Lease, tpl, sum, key, rootRel string) (string, error) {
	session := reqKeyName(filepath.Base(pol.SessionRepo()))
	master := pol.ProjectCacheDir()
	if session == "" || master == "" {
		return "", fmt.Errorf("no requirement to keep a venv for")
	}
	base := filepath.Join(master, uvReqDir, session)
	if err := os.MkdirAll(base, 0o700); err != nil {
		return "", err
	}
	unlock, err := flock(filepath.Join(base, ".lock"), syscall.LOCK_EX)
	if err != nil {
		return "", err
	}
	defer unlock()
	dir := filepath.Join(base, key+"-"+sum[:16])
	venv := filepath.Join(dir, "venv")
	if b, err := os.ReadFile(filepath.Join(dir, "from")); err == nil && string(b) == lease.Name && isDir(venv) {
		return venv, nil
	}
	es, _ := os.ReadDir(base)
	for _, e := range es { // an older lock of this root, or a half-made one
		if strings.HasPrefix(e.Name(), key+"-") {
			removeAllWritable(filepath.Join(base, e.Name()))
		}
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	fail := func(err error) (string, error) {
		removeAllWritable(dir)
		return "", err
	}
	if err := CloneTree(tpl, venv); err != nil {
		return fail(err)
	}
	setWritable(venv, true)
	var out bytes.Buffer
	ex, err := l.Run(ctx, pol.ForVenvBuild(venv), []string{"uv", "sync", "--frozen", "--no-install-project"},
		IO{Stdout: &out, Stderr: &out, Dir: rootRel, NoGoCache: true, Nice: true,
			ExtraEnv: map[string]string{"UV_PROJECT_ENVIRONMENT": venv}})
	if err != nil || ex.Code != 0 {
		return fail(fmt.Errorf("uv sync: exit %d, %v: %s", ex.Code, err, strings.TrimSpace(out.String())))
	}
	if err := os.WriteFile(filepath.Join(dir, "from"), []byte(lease.Name), 0o600); err != nil {
		return fail(err)
	}
	return venv, nil
}

// RemoveRequirementVenvs deletes the venvs kept for the session repo sessionDir
// under the cache master (D-592): they live as long as the requirement's
// workspace. Missing ones are not an error; the removal is best effort.
func RemoveRequirementVenvs(master, sessionDir string) {
	if name := reqKeyName(filepath.Base(sessionDir)); name != "" && master != "" {
		removeAllWritable(filepath.Join(master, uvReqDir, name))
	}
}
