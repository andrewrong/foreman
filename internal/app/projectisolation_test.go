package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/clock"
	"github.com/andrewrong/foreman/internal/forge/ops"
	"github.com/andrewrong/foreman/internal/pipeline/lifecycle"
	"github.com/andrewrong/foreman/internal/resource/ledger"
	"github.com/andrewrong/foreman/internal/spec/model"
	wsgit "github.com/andrewrong/foreman/internal/workspace/git"
)

const isoToken = "tok-0123456789abcdef" // gitleaks:allow fake test value

// isoConfig is a daemon config with one good project "good"; the extra
// projects are added by the caller. A remote that does not exist makes that
// project's first clone fail.
func isoConfig(t *testing.T, more ...ProjectConfig) Config {
	t.Helper()
	hub := newWorkflowHub(t)
	return Config{Home: shortHome(t), Project: "good", Remote: seedRemote(t, shortHome(t)), Repo: ops.Repo{Owner: "acme", Name: "good"},
		More:       more,
		GitHubBase: hub.srv.URL, GitHubToken: isoToken, Clock: clock.NewFake(time.Unix(1_800_000_000, 0)), Harness: "scripted",
		Models:     map[string]string{},
		SessionGit: wsgit.Identity{Name: "foreman-session", Email: "foreman-session@users.noreply.example"},
		Path:       wsgit.SystemPath(), Ledger: ledger.New()}
}

func badProject(t *testing.T, name string) ProjectConfig {
	t.Helper()
	// the path carries the token value so the test can see the error is scrubbed
	return ProjectConfig{Name: name, Remote: filepath.Join(shortHome(t), "missing-"+isoToken+".git"), Repo: ops.Repo{Owner: "acme", Name: name}}
}

func failedLine(a *App, name string) string {
	for _, l := range a.StartupLines() {
		if strings.Contains(l, name) && strings.Contains(l, "FAIL") {
			return l
		}
	}
	return ""
}

// test:project-wire-failure-skips-project (D-306): a project whose wiring
// fails (first clone of its mirror) is skipped; the daemon composes and serves
// the others. Nothing is scheduled for it, a draft for it is refused as an
// unknown project, and `foreman status` shows a failed startup line that names
// it, without the token.
func TestProjectWireFailureSkipsProject(t *testing.T) {
	cfg := isoConfig(t, badProject(t, "bad"))
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatalf("one failing project stopped the daemon: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	if len(a.Projects) != 1 || a.Project.ProjectID != "good" {
		t.Fatalf("served projects %v, want only good", a.Projects)
	}
	if got := a.Sched.Projects(); len(got) != 1 || got[0] != "good" {
		t.Errorf("scheduler knows %v, want only good", got)
	}
	_, _, err = a.Sched.Drafts().SubmitProgram(context.Background(), "bad", model.Draft{})
	if err == nil || !strings.Contains(err.Error(), lifecycle.ErrUnknownProject.Error()) {
		t.Errorf("draft for the skipped project: %v, want unknown project", err)
	}
	line := failedLine(a, "bad")
	if line == "" {
		t.Fatalf("no failed startup line names the project: %q", a.StartupLines())
	}
	if strings.Contains(line, isoToken) {
		t.Errorf("startup line leaks the token: %s", line)
	}
}

// test:first-project-wire-failure-skips-project (D-306): the first project
// failing is skipped too; the next one becomes the first.
func TestFirstProjectWireFailureSkipsProject(t *testing.T) {
	cfg := isoConfig(t)
	good := ProjectConfig{Name: cfg.Project, Remote: cfg.Remote, Repo: cfg.Repo}
	bad := badProject(t, "bad")
	cfg.Project, cfg.Remote, cfg.Repo, cfg.More = bad.Name, bad.Remote, bad.Repo, []ProjectConfig{good}
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatalf("first project failing stopped the daemon: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	if len(a.Projects) != 1 || a.Project.ProjectID != "good" {
		t.Fatalf("served projects %v, want only good", a.Projects)
	}
}

// test:all-projects-wire-failure-stops-daemon (D-306): every project failing
// leaves nothing to serve; that stays a startup error.
func TestAllProjectsWireFailureStopsDaemon(t *testing.T) {
	cfg := isoConfig(t)
	bad := badProject(t, "bad")
	cfg.Project, cfg.Remote, cfg.Repo = bad.Name, bad.Remote, bad.Repo
	a, err := Compose(context.Background(), cfg)
	if err == nil {
		a.Close()
		t.Fatal("no project could be wired, but Compose succeeded")
	}
}

// test:tracked-wire-failure-skips-project (D-306): the same for a
// tracking-only project.
func TestTrackedWireFailureSkipsProject(t *testing.T) {
	cfg := isoConfig(t)
	bad := badProject(t, "tbad")
	cfg.Tracked = []TrackedConfig{{Name: bad.Name, Remote: bad.Remote, Branch: "main", Repo: bad.Repo}}
	a, err := Compose(context.Background(), cfg)
	if err != nil {
		t.Fatalf("a failing tracking-only project stopped the daemon: %v", err)
	}
	t.Cleanup(func() { a.Close() })
	if len(a.TrackingProjects()) != 0 || len(a.Projects) != 1 {
		t.Errorf("tracked %v projects %v", a.TrackingProjects(), a.Projects)
	}
	if line := failedLine(a, "tbad"); line == "" || strings.Contains(line, isoToken) {
		t.Errorf("startup lines %q: want a failed line naming tbad without the token", a.StartupLines())
	}
}
