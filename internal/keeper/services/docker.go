package services

import (
	"fmt"
	"path/filepath"
	"regexp"
)

// DefaultCompose is the compose file of a docker service when none is named.
const DefaultCompose = "compose.yaml"

var imageRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._/-]*$`)

// finishDocker validates the docker-only keys and refuses every key that
// describes a process keeper builds or supervises itself (D-345).
func (s *Service) finishDocker(add func(format string, a ...any)) {
	if s.Compose == "" {
		s.Compose = DefaultCompose
	}
	if !filepath.IsLocal(s.Compose) {
		add("compose %q is not a relative path inside the repository", s.Compose)
	}
	if s.Image == "" {
		s.Image = s.Name
	}
	if !imageRe.MatchString(s.Image) {
		add("image %q must match %s", s.Image, imageRe)
	}
	for _, k := range []struct {
		key string
		set bool
	}{
		{"boot", s.Boot}, {"build", len(s.Build) > 0}, {"run", len(s.Run) > 0}, {"artifacts", len(s.Artifacts) > 0},
		{"lifecycle", s.Lifecycle != ""}, {"migrate", len(s.Migrate) > 0}, {"migrate_check", len(s.MigrateCheck) > 0},
		{"exclusive", s.Exclusive}, {"restart_unhealthy", s.RestartUnhealthyS != ""}, {"share_build", s.ShareBuild},
		{"settle_ignore_health", s.SettleIgnoreHlth}, {"stop_grace", s.StopGraceS != ""},
	} {
		if k.set {
			add("%s is not allowed for way = \"docker\": docker compose builds and runs the service", k.key)
		}
	}
}

// dockerOnlyKeys complains about docker-only keys on a host service.
func (s *Service) dockerOnlyKeys(add func(format string, a ...any)) {
	for _, k := range []struct{ key, val string }{{"compose", s.Compose}, {"image", s.Image}} {
		if k.val != "" {
			add("%s only applies to way = \"docker\"", k.key)
		}
	}
}

func wayError(way string) error {
	return fmt.Errorf("way %q: must be host or docker (or install, or external without a repo)", way)
}
