package revision

import (
	"context"
	"strings"
	"testing"
)

// test:config-ignores-dot-files (D-348): a file whose name starts with "." in
// the config directory is not part of the configuration: dropping one in
// (the half-way copy of an atomic install) is neither refused nor announced,
// and nothing is recorded or loaded for it.
func TestConfigIgnoresDotFiles(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()
	rev0, _ := r.s.Current(ctx)

	r.write("projects/.pairfob.toml", "github_repo = \"acme/pairfob\"\n") // no l0, as in the incident
	r.write("projects/.stage-demo.toml.tmp", "garbage = [")
	r.rl.Tick(ctx)
	r.rl.Tick(ctx)
	if len(r.notices) != 0 {
		t.Fatalf("a dot file produced notices: %v", r.notices)
	}
	if st := r.status(); strings.Contains(st, "已拒绝") || strings.Contains(st, "pairfob") {
		t.Fatalf("a dot file shows in status: %q", st)
	}
	if rev, _ := r.s.Current(ctx); rev != rev0 {
		t.Fatalf("a dot file recorded revision %d", rev)
	}

	r.write("projects/pairfob.toml", "github_repo = \"acme/pairfob\"\n") // the rename: now it counts and is refused
	r.rl.Tick(ctx)
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], "pairfob.toml") {
		t.Fatalf("the renamed file must be judged: %v", r.notices)
	}
}
