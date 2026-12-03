package revision

import (
	"context"
	"strings"
	"testing"
)

// test:config-reload-applies-migration-dirs (D-235): pr.migration_dirs follows
// the file without a restart report; an absolute directory is refused as a
// whole edit and the old value stays.
func TestConfigReloadAppliesMigrationDirs(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()

	r.write("projects/demo.toml", projBody+"[pr]\nmigration_dirs = [\"db/migrations/\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.MigrationDirs) != 1 || pr.MigrationDirs[0] != "db/migrations/" {
		t.Fatalf("migration_dirs not applied live: %+v", pr)
	}
	if strings.Contains(r.status(), "需重启") {
		t.Fatalf("migration_dirs reported as needing a restart: %q", r.status())
	}

	r.write("projects/demo.toml", projBody+"[pr]\nmigration_dirs = [\"/abs\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.MigrationDirs) != 1 || !strings.Contains(r.status(), "已拒绝") {
		t.Fatalf("an absolute directory must be refused and the old value kept: %+v, status %q", pr, r.status())
	}
}
