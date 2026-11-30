package revision

import (
	"context"
	"strings"
	"testing"
)

// test:config-reload-applies-body-check (D-165): pr.body_check follows the
// file like the other two pr keys, without a restart report; an empty program
// is refused as a whole edit.
func TestConfigReloadAppliesBodyCheck(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()

	r.write("projects/demo.toml", projBody+"[pr]\nbody_check = [\"scripts/contracts\", \"--body\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.BodyCheck) != 2 || pr.BodyCheck[0] != "scripts/contracts" {
		t.Fatalf("body_check not applied live: %+v", pr)
	}
	if strings.Contains(r.status(), "需重启") {
		t.Fatalf("body_check reported as needing a restart: %q", r.status())
	}

	r.write("projects/demo.toml", projBody+"[pr]\nbody_check = [\"\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.BodyCheck) != 2 || !strings.Contains(r.status(), "已拒绝") {
		t.Fatalf("an empty program must be refused and the old value kept: %+v, status %q", pr, r.status())
	}
}
