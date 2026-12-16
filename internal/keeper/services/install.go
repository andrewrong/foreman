package services

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// WayInstall is a project keeper builds and copies into a fixed directory
// instead of supervising a process (D-458).
const WayInstall = "install"

// IsInstall reports whether s is an install service.
func (s *Service) IsInstall() bool { return s.Way == WayInstall }

// finishInstall validates an install service: repo, artifacts and an absolute
// install_dir are required, build is optional, and every key that describes a
// supervised process is refused.
func (s *Service) finishInstall(add func(format string, a ...any)) {
	if !filepath.IsAbs(s.InstallDir) {
		add("install_dir %q must be an absolute path", s.InstallDir)
	}
	if len(s.Artifacts) == 0 {
		add("artifacts is empty")
	}
	seen := map[string]string{}
	for _, a := range s.Artifacts {
		if !filepath.IsLocal(a) {
			add("artifact %q is not a relative path inside the workspace", a)
			continue
		}
		if prev, dup := seen[filepath.Base(a)]; dup {
			add("artifacts %s and %s install to the same file", prev, a)
		}
		seen[filepath.Base(a)] = a
	}
	if len(s.Verify) > 0 && s.Verify[0] == "" {
		add("verify has an empty program")
	}
	s.modes = map[string]fs.FileMode{}
	for name, v := range s.InstallModes {
		m, err := strconv.ParseUint(v, 8, 32)
		if _, ok := seen[filepath.Base(name)]; err != nil || m > 0o777 || !ok || filepath.Base(name) != name && !contains(s.Artifacts, name) {
			add("install_modes %q = %q: want an octal mode for a listed artifact", name, v)
			continue
		}
		s.modes[name] = fs.FileMode(m)
	}
	for _, k := range []struct {
		key string
		set bool
	}{
		{"run", len(s.Run) > 0}, {"health", s.Health != ""}, {"lifecycle", s.Lifecycle != ""}, {"boot", s.Boot},
		{"env", len(s.Env) > 0}, {"settle_wait", s.SettleWaitS != ""}, {"settle_every", s.SettleEveryS != ""},
		{"settle_ok", s.SettleOK != 0}, {"settle_ignore_health", s.SettleIgnoreHlth}, {"restart_unhealthy", s.RestartUnhealthyS != ""},
		{"stop_grace", s.StopGraceS != ""}, {"busy_check", len(s.BusyCheck) > 0}, {"busy_exit", len(s.BusyExit) > 0},
		{"busy_max", s.BusyMaxS != ""}, {"migrate", len(s.Migrate) > 0}, {"migrate_check", len(s.MigrateCheck) > 0},
		{"migrate_paths", len(s.MigratePaths) > 0}, {"migrate_timeout", s.MigrateTimeoutS != ""}, {"exclusive", s.Exclusive},
		{"share_build", s.ShareBuild}, {"compose", s.Compose != ""}, {"image", s.Image != ""},
	} {
		if k.set {
			add("%s is not allowed for way = \"install\": an install service has no process to run or watch", k.key)
		}
	}
}

// installOnlyKeys complains about install-only keys on a non-install service.
func (s *Service) installOnlyKeys(add func(format string, a ...any)) {
	if s.InstallDir != "" || len(s.InstallModes) > 0 || len(s.Verify) > 0 {
		add("install_dir, install_modes and verify only apply to way = \"install\"")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

// ArtifactMode is the mode an artifact is installed with: the install_modes
// entry, else src (the mode it was built with).
func (s *Service) ArtifactMode(artifact string, src fs.FileMode) fs.FileMode {
	if m, ok := s.modes[artifact]; ok {
		return m
	}
	return src.Perm()
}

// InstallFiles copies every artifact from srcDir into install_dir under its
// base name. Each file is written to a temp file beside its target and all are
// renamed only once every one is staged, so a failure leaves the old files and
// no temp files, and a reader of an old file keeps a whole file.
func (s *Service) InstallFiles(srcDir string) error {
	if err := os.MkdirAll(s.InstallDir, 0o755); err != nil {
		return err
	}
	type staged struct{ tmp, dst string }
	var done []staged
	cleanup := func() {
		for _, f := range done {
			os.Remove(f.tmp)
		}
	}
	for _, a := range s.Artifacts {
		tmp, err := s.stage(srcDir, a)
		if err != nil {
			cleanup()
			return fmt.Errorf("install %s: %w", a, err)
		}
		done = append(done, staged{tmp, filepath.Join(s.InstallDir, filepath.Base(a))})
	}
	for i, f := range done {
		if err := os.Rename(f.tmp, f.dst); err != nil {
			cleanup()
			return fmt.Errorf("install %s: %w", s.Artifacts[i], err)
		}
	}
	return nil
}

// stage writes one artifact to a hidden temp file in install_dir and returns
// its path. Forks wait only while the file is open for writing, so a child never
// inherits it (a still-open file makes exec fail with "text file busy").
func (s *Service) stage(srcDir, artifact string) (string, error) {
	in, err := os.Open(filepath.Join(srcDir, artifact))
	if err != nil {
		return "", err
	}
	defer in.Close()
	fi, err := in.Stat()
	if err != nil {
		return "", err
	}
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	out, err := os.CreateTemp(s.InstallDir, "."+filepath.Base(artifact)+".*")
	if err != nil {
		return "", err
	}
	_, err = io.Copy(out, in)
	if err == nil {
		err = out.Chmod(s.ArtifactMode(artifact, fi.Mode()))
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(out.Name())
		return "", err
	}
	return out.Name(), nil
}
