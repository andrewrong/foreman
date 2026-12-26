package services

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Defaults of the optional deploy keys.
const (
	DefaultBusyMax        = time.Hour
	DefaultMigrateTimeout = 10 * time.Minute
	// BusyExitDefault is the busy_check exit code that means "busy".
	BusyExitDefault = 75
)

// DefaultMigratePaths is what migrate_paths means when it is not written.
func DefaultMigratePaths() []string { return []string{"migrations/"} }

// window is a daily time range in a zone; from == to is not allowed.
type window struct {
	from, to int // minutes after midnight
	zone     *time.Location
}

func parseClock(s string) (int, error) {
	t, err := time.Parse("15:04", strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("%q is not HH:MM", s)
	}
	return t.Hour()*60 + t.Minute(), nil
}

func parseWindow(spec, zone string) (*window, error) {
	if spec == "" {
		if zone != "" {
			return nil, errors.New("deploy_zone needs deploy_window")
		}
		return nil, nil
	}
	a, b, ok := strings.Cut(spec, "-")
	if !ok {
		return nil, fmt.Errorf("deploy_window %q is not HH:MM-HH:MM", spec)
	}
	w := &window{zone: time.Local}
	var err error
	if w.from, err = parseClock(a); err != nil {
		return nil, fmt.Errorf("deploy_window: %w", err)
	}
	if w.to, err = parseClock(b); err != nil {
		return nil, fmt.Errorf("deploy_window: %w", err)
	}
	if w.from == w.to {
		return nil, fmt.Errorf("deploy_window %q is empty", spec)
	}
	if zone != "" {
		if w.zone, err = time.LoadLocation(zone); err != nil {
			return nil, fmt.Errorf("deploy_zone %q: %w", zone, err)
		}
	}
	return w, nil
}

// InWindow reports whether an automatic deploy may start at now; a service
// with no deploy_window is always inside.
func (s *Service) InWindow(now time.Time) bool {
	w := s.window
	if w == nil {
		return true
	}
	t := now.In(w.zone)
	m := t.Hour()*60 + t.Minute()
	if w.from < w.to {
		return m >= w.from && m < w.to
	}
	return m >= w.from || m < w.to // crosses midnight
}

// WindowStart is when the window the service is in or waits for opens (D-438):
// the latest opening while now is inside it, the next one while outside. false
// when the service has no deploy_window.
func (s *Service) WindowStart(now time.Time) (time.Time, bool) {
	w := s.window
	if w == nil {
		return time.Time{}, false
	}
	t := now.In(w.zone)
	open := time.Date(t.Year(), t.Month(), t.Day(), w.from/60, w.from%60, 0, 0, w.zone)
	switch {
	case s.InWindow(now) && open.After(t): // opened yesterday, window crosses midnight
		open = time.Date(t.Year(), t.Month(), t.Day()-1, w.from/60, w.from%60, 0, 0, w.zone)
	case !s.InWindow(now) && !open.After(t):
		open = time.Date(t.Year(), t.Month(), t.Day()+1, w.from/60, w.from%60, 0, 0, w.zone)
	}
	return open, true
}

// WindowText is the deploy window as shown to the owner (D-437): the range with
// its zone, and when it next opens in now's own (local) zone. A window written
// without a zone is in local time. Empty when the service has no window.
func (s *Service) WindowText(now time.Time) string {
	w := s.window
	if w == nil {
		return ""
	}
	zone := s.DeployZone
	if zone == "" {
		zone = "（本地时区）"
	} else {
		zone = " " + zone
	}
	t := now.In(w.zone)
	open := time.Date(t.Year(), t.Month(), t.Day(), w.from/60, w.from%60, 0, 0, w.zone)
	if !open.After(t) {
		open = time.Date(t.Year(), t.Month(), t.Day()+1, w.from/60, w.from%60, 0, 0, w.zone)
	}
	return fmt.Sprintf("%s%s，本地 %s 开", s.DeployWindow, zone, open.In(now.Location()).Format("15:04"))
}

// BusyCodes are the exit codes of busy_check that mean "busy".
func (s *Service) BusyCodes() []int {
	if len(s.BusyExit) == 0 {
		return []int{BusyExitDefault}
	}
	return s.BusyExit
}

// Affected reports whether a change of the files (repo-relative) is one that
// deploys this service: no deploy_paths means every change does.
func (s *Service) Affected(changed []string) bool {
	return len(s.DeployPaths) == 0 || len(matching(s.DeployPaths, changed)) > 0
}

// MigrationChanged reports whether a change of the files touches migrate_paths
// (default migrations/).
func (s *Service) MigrationChanged(changed []string) bool {
	paths := s.MigratePaths
	if len(paths) == 0 {
		paths = DefaultMigratePaths()
	}
	return len(matching(paths, changed)) > 0
}

func (s *Service) finishDeploy() error {
	var errs []error
	for _, d := range []struct {
		src  string
		def  time.Duration
		dst  *time.Duration
		name string
	}{{s.StopGraceS, 0, &s.StopGrace, "stop_grace"}, {s.BusyMaxS, DefaultBusyMax, &s.BusyMax, "busy_max"},
		{s.MigrateTimeoutS, DefaultMigrateTimeout, &s.MigrateTimeout, "migrate_timeout"}} {
		if d.src == "" {
			*d.dst = d.def
			continue
		}
		v, err := parseDur(d.src, d.def, d.name)
		if err != nil {
			errs = append(errs, err)
		}
		*d.dst = v
	}
	if len(s.BusyCheck) == 0 && (len(s.BusyExit) > 0 || s.BusyMaxS != "") {
		errs = append(errs, errors.New("busy_exit and busy_max need busy_check"))
	}
	if len(s.Migrate) == 0 && (len(s.MigratePaths) > 0 || s.MigrateTimeoutS != "") {
		errs = append(errs, errors.New("migrate_paths and migrate_timeout need migrate"))
	}
	if len(s.Migrate) > 0 && len(s.DeployHoldPaths) > 0 {
		errs = append(errs, errors.New("migrate and deploy_hold_paths are exclusive: a service that migrates by itself does not ask the owner about the same files"))
	}
	for _, c := range s.BusyExit {
		if c <= 0 || c > 255 {
			errs = append(errs, fmt.Errorf("busy_exit %d is not an exit code of 1 to 255", c))
		}
	}
	if s.Exclusive && s.Health == "" {
		errs = append(errs, errors.New("exclusive needs health"))
	}
	var err error
	if s.window, err = parseWindow(s.DeployWindow, s.DeployZone); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// BuildArgv is the command a build runs: the declared build argv after
// prefix (keeper passes `mise exec --`, D-417), refused first by CheckBuild.
// The keeper deploy and the onboarding rehearsal (D-425) both form the build
// command here, so they cannot disagree on it.
func (s *Service) BuildArgv(prefix []string) ([]string, error) {
	if err := s.CheckBuild(); err != nil {
		return nil, err
	}
	return append(append([]string(nil), prefix...), s.Build...), nil
}

// CheckBuild refuses a build argv that pins tool paths: an argument that
// assigns PATH= or GOROOT= (D-417). Tool versions come only from the
// repository's mise.toml. It is not part of Finish: one pinned service must not
// fail the whole file; the deploy of that service is refused instead.
func (s *Service) CheckBuild() error {
	for _, a := range s.Build {
		if strings.HasPrefix(a, "PATH=") || strings.HasPrefix(a, "GOROOT=") {
			k, _, _ := strings.Cut(a, "=")
			return fmt.Errorf("服务 %s 的 build 写死了工具路径（%s=…）：工具版本只来自仓库的 mise.toml，请去掉 %s= 这一项，build 只写构建命令本身（例如 [\"/bin/bash\", \"scripts/build-release.sh\"]），并在仓库的 mise.toml 里声明 go、bun 等版本", s.Name, k, k)
		}
	}
	return nil
}

// LongestDeploy is how long a deploy or restart of s may block the keeper's
// round (D-628): an hour covers web build, build, start, health and rollback;
// the owner's own command also waits busy_max for an idle service.
func (s *Service) LongestDeploy(manual bool) time.Duration {
	d := time.Hour
	if manual && len(s.BusyCheck) > 0 {
		d += s.BusyMax
	}
	if len(s.Migrate) > 0 {
		d += s.MigrateTimeout
	}
	return d
}
