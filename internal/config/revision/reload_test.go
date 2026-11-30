package revision

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/config/schema"
)

// reloadRig is a real config directory under a temp FOREMAN_HOME, a Reloader
// that started from it, and the notices it sent.
type reloadRig struct {
	*env
	rl      *Reloader
	notices []string
}

func (r *reloadRig) write(rel, body string) {
	r.t.Helper()
	p := filepath.Join(r.home, schema.Dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		r.t.Fatal(err)
	}
}

func (r *reloadRig) status() string { return strings.Join(r.rl.StatusLines(), "\n") }

func newReloadRig(t *testing.T) *reloadRig {
	t.Helper()
	r := &reloadRig{env: newEnv(t)}
	r.write("runtime.toml", rt(4))
	r.write("roles.toml", rolesBody(""))
	r.write("projects/demo.toml", projBody+"[pr]\nbody_append = \"Closes the loop.\"\nbody_must_match = [\"Closes\"]\n")
	baked, err := schema.Load(r.home)
	if err != nil {
		t.Fatal(err)
	}
	r.rl, err = NewReloader(context.Background(), r.s, baked, func(s string) { r.notices = append(r.notices, s) })
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// test:config-reload-applies-project-key (D-161): editing a project file while
// foremand runs takes effect on the next tick, as a new revision, and is not
// reported as needing a restart.
func TestConfigReloadAppliesProjectKey(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()
	rev0, _ := r.s.Current(ctx)
	if rev0 == 0 || !strings.Contains(r.status(), "配置 revision：1") {
		t.Fatalf("startup revision %d, status %q", rev0, r.status())
	}
	if pr := r.rl.PR("demo"); pr.BodyAppend != "Closes the loop." || len(pr.BodyMustMatch) != 1 {
		t.Fatalf("PR at start: %+v", pr)
	}

	r.rl.Tick(ctx) // nothing changed
	if len(r.notices) != 0 {
		t.Fatalf("notice without a change: %v", r.notices)
	}

	r.write("projects/demo.toml", projBody) // the owner removes both PR keys
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); pr.BodyAppend != "" || len(pr.BodyMustMatch) != 0 {
		t.Fatalf("PR after the edit: %+v (stale config in force)", pr)
	}
	rev1, _ := r.s.Current(ctx)
	if rev1 != rev0+1 || !strings.Contains(r.status(), "配置 revision：2") {
		t.Fatalf("revision %d -> %d, status %q", rev0, rev1, r.status())
	}
	if strings.Contains(r.status(), "需重启") || len(r.notices) != 1 || !strings.Contains(r.notices[0], "revision 2") {
		t.Fatalf("a PR-key edit is live: status %q notices %v", r.status(), r.notices)
	}
	r.rl.Tick(ctx) // the same content is not judged twice
	if rev, _ := r.s.Current(ctx); rev != rev1 || len(r.notices) != 1 {
		t.Fatalf("second tick changed things: rev %d notices %v", rev, r.notices)
	}
}

// test:config-reload-rejects-invalid-edit (D-161): an edit that fails schema
// validation changes nothing in force, records no revision, tells the owner
// once and shows in status until a valid edit replaces it.
func TestConfigReloadRejectsInvalidEdit(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()
	rev0, _ := r.s.Current(ctx)

	r.write("projects/demo.toml", projBody+"[pr]\nbody_apend = \"typo\"\n")
	r.rl.Tick(ctx)
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); pr.BodyAppend != "Closes the loop." {
		t.Fatalf("the old configuration must stay in force, PR append = %q", pr.BodyAppend)
	}
	if rev, _ := r.s.Current(ctx); rev != rev0 {
		t.Fatalf("an invalid edit recorded revision %d", rev)
	}
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], "已拒绝") || !strings.Contains(r.notices[0], "body_apend") {
		t.Fatalf("notices: %v", r.notices)
	}
	if st := r.status(); !strings.Contains(st, "已拒绝") || !strings.Contains(st, "配置 revision：1") {
		t.Fatalf("status: %q", st)
	}

	r.write("projects/demo.toml", projBody+"[pr]\nbody_append = \"fixed\"\n")
	r.rl.Tick(ctx)
	if pr := r.rl.PR("demo"); pr.BodyAppend != "fixed" || strings.Contains(r.status(), "已拒绝") {
		t.Fatalf("after the fix: append %q status %q", pr.BodyAppend, r.status())
	}
}

// test:config-reload-flags-restart-keys (D-161): a key foremand cannot apply
// while running is reported as needing a restart, naming the file, and the
// report goes away when the edit is undone.
func TestConfigReloadFlagsRestartKeys(t *testing.T) {
	r := newReloadRig(t)
	ctx := context.Background()

	r.write("runtime.toml", rt(8))
	r.write("projects/demo.toml", strings.Replace(projBody, `"main"`, `"trunk"`, 1)+"[pr]\nbody_append = \"x\"\n")
	r.rl.Tick(ctx)
	st := r.status()
	if !strings.Contains(st, "配置已改，需重启生效") || !strings.Contains(st, "runtime.toml") || !strings.Contains(st, "projects/demo.toml") {
		t.Fatalf("status: %q", st)
	}
	if len(r.notices) != 1 || !strings.Contains(r.notices[0], "foreman restart") {
		t.Fatalf("notices: %v", r.notices)
	}
	if pr := r.rl.PR("demo"); pr.BodyAppend != "x" {
		t.Fatalf("the live key of the same edit must still apply, got %q", pr.BodyAppend)
	}

	r.write("runtime.toml", rt(4))
	r.write("projects/demo.toml", projBody+"[pr]\nbody_append = \"x\"\n")
	r.rl.Tick(ctx)
	if strings.Contains(r.status(), "需重启") {
		t.Fatalf("restart report outlived the undone edit: %q", r.status())
	}
}
