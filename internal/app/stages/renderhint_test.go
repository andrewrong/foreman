package stages

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched"
	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
)

// test:reviewer-context-points-at-project-render-route (D-564): the context of
// a session that must render a page names the project's own screenshot or
// render scripts found in its checkout, and tells it to inject made-up data
// when no fixture exists instead of starting a service or database; files
// under dependency and build directories are not offered, and a project
// without such scripts gets the generic instruction alone.
func TestReviewerContextPointsAtProjectRenderRoute(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	for _, f := range []string{"web/e2e/shots.spec.ts", "tools/render-page.sh", "web/node_modules/pkg/screenshot.js", "dist/shot.js", "docs/readme.md"} {
		p := filepath.Join(repo, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	s := Session{Shell: "/opt/shell/chrome-headless-shell", AttachRoot: t.TempDir()}
	job := func(role, dir string) sched.SessionJob {
		return sched.SessionJob{RunID: "r1", StepID: "r/S1", Role: role, SessionRepo: dir, RunDir: t.TempDir(),
			Brief: sched.Brief{Role: role, StepID: "r/S1", Goal: "g", Design: []rows.DesignFile{{Req: "R-1", Name: "home.png", Note: "home"}}}}
	}
	for _, role := range []string{sched.RoleReviewer, sched.RoleCoder} {
		got := s.request(job(role, repo)).Context
		sec := got[strings.Index(got, "## Design attachments"):]
		for _, want := range []string{"web/e2e/shots.spec.ts", "tools/render-page.sh", "test data", "Go service", "database"} {
			if !strings.Contains(sec, want) {
				t.Errorf("%s design section lacks %q:\n%s", role, want, sec)
			}
		}
		for _, no := range []string{"node_modules", "dist/shot.js", "readme.md"} {
			if strings.Contains(sec, no) {
				t.Errorf("%s design section offers %q:\n%s", role, no, sec)
			}
		}
	}
	bare := s.request(job(sched.RoleReviewer, t.TempDir())).Context
	if !strings.Contains(bare, "test data") || strings.Contains(bare, "Render scripts found") {
		t.Errorf("a project without render scripts must get the generic instruction only:\n%s", bare)
	}
}
