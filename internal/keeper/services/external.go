package services

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// WayExternal is a program keeper supervises but does not build or deploy: it
// has no repo, releases or current link (D-357).
const WayExternal = "external"

// External reports whether s is a no-repo service.
func (s *Service) External() bool { return s.Way == WayExternal }

// finishExternal validates an external service: only run, env, health, boot,
// dir and restart_unhealthy may be set, and the supervision defaults are filled.
func (s *Service) finishExternal(home string) error {
	var errs []error
	add := func(format string, a ...any) { errs = append(errs, fmt.Errorf(format, a...)) }
	if !nameRe.MatchString(s.Name) {
		add("name must match %s", nameRe)
	}
	var set []string
	for _, f := range []struct {
		key string
		set bool
	}{
		{"repo", s.Repo != ""}, {"build", len(s.Build) > 0}, {"artifacts", len(s.Artifacts) > 0}, {"deploy", s.Deploy != ""},
		{"deploy_paths", len(s.DeployPaths) > 0}, {"deploy_hold_paths", len(s.DeployHoldPaths) > 0}, {"lifecycle", s.Lifecycle != ""},
		{"busy_check", len(s.BusyCheck) > 0}, {"migrate_check", len(s.MigrateCheck) > 0}, {"migrate", len(s.Migrate) > 0},
		{"migrate_paths", len(s.MigratePaths) > 0}, {"migrate_timeout", s.MigrateTimeoutS != ""}, {"exclusive", s.Exclusive},
		{"stop_grace", s.StopGraceS != ""}, {"busy_exit", len(s.BusyExit) > 0}, {"busy_max", s.BusyMaxS != ""},
		{"ci_workflows", len(s.CIWorkflows) > 0}, {"deploy_window", s.DeployWindow != ""}, {"deploy_zone", s.DeployZone != ""},
		{"deploy_window_weekend", s.DeployWindowWeekend != ""},
		{"settle_wait", s.SettleWaitS != ""}, {"settle_every", s.SettleEveryS != ""}, {"settle_ok", s.SettleOK != 0},
		{"settle_ignore_health", s.SettleIgnoreHlth}, {"keep", s.Keep != 0}, {"share_build", s.ShareBuild}, {"log_max", s.LogMax != 0},
	} {
		if f.set {
			set = append(set, f.key)
		}
	}
	if len(set) > 0 {
		add("external service: %s not allowed (an external service has no repo, build or deploy: only run, env, health, boot, dir and restart_unhealthy)", strings.Join(set, ", "))
	}
	if len(s.Run) == 0 {
		add("run is empty")
	}
	if s.Health != "" && !loopbackHTTP(s.Health) {
		add("health %q must be an http URL on 127.0.0.1 or localhost", s.Health)
	}
	var err error
	if s.RestartUnhealthy, err = parseDur(s.RestartUnhealthyS, DefaultUnhealthy, "restart_unhealthy"); err != nil {
		errs = append(errs, err)
	}
	s.SettleWait, s.SettleEvery, s.SettleOK, s.LogMax = DefaultSettleWait, DefaultSettleEvery, DefaultSettleOK, DefaultLogMax
	if s.Dir == "" {
		s.Dir = filepath.Join(home, "services", s.Name)
	}
	return errors.Join(append(errs, s.finishCheck(), s.finishTailnet())...)
}
