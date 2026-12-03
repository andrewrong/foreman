package revision

import (
	"context"
	"strings"
	"testing"
)

// test:config-reload-applies-body-derive (D-258): pr.body_derive follows the
// file live without a restart report; an empty program refuses the whole edit.
func TestConfigReloadAppliesBodyDerive(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()

	r.write("projects/demo.toml", projBody+"[pr]\nbody_derive = [\"scripts/contracts\", \"--derive\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.BodyDerive) != 2 || pr.BodyDerive[0] != "scripts/contracts" {
		t.Fatalf("body_derive not applied live: %+v", pr)
	}
	if strings.Contains(r.status(), "需重启") {
		t.Fatalf("body_derive reported as needing a restart: %q", r.status())
	}

	r.write("projects/demo.toml", projBody+"[pr]\nbody_derive = [\"\"]\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); len(pr.BodyDerive) != 2 || !strings.Contains(r.status(), "已拒绝") {
		t.Fatalf("an empty program must be refused and the old value kept: %+v, status %q", pr, r.status())
	}
}
