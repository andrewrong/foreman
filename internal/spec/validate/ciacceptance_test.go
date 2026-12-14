package validate

import (
	"errors"
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/spec/model"
)

func draftWith(a model.Acceptance) model.Draft {
	d := readyDraft()
	a.ID, a.EARS = "A1", "系统应当记录每次转移"
	d.Spec.Outcome = []model.Acceptance{a}
	return d
}

func problemsOf(d model.Draft, env LocalEnv) string {
	p, _, _ := DraftFor(d, env)
	return strings.Join(p, "\n")
}

// test:acceptance-ci-kind-validates (D-296): verify=ci names CI jobs, needs no
// sandbox_ok, and an empty job list is rejected.
func TestAcceptanceCiKindValidates(t *testing.T) {
	ok := draftWith(model.Acceptance{Verify: model.VerifyCI, VerifyDetail: "test-pg, lint: TestX needs a real PostgreSQL"})
	if p := problemsOf(ok, LocalEnv{}); p != "" {
		t.Fatalf("ci item must be accepted without sandbox_ok: %s", p)
	}
	if got := model.CIJobs("test-pg, lint: TestX needs PG"); len(got) != 2 || got[0] != "test-pg" || got[1] != "lint" {
		t.Errorf("CIJobs = %v", got)
	}
	bad := draftWith(model.Acceptance{Verify: model.VerifyCI, VerifyDetail: ": only a note"})
	if p := problemsOf(bad, LocalEnv{}); !strings.Contains(p, "E-ACC.ci.jobs") {
		t.Errorf("a ci item without a job name must be rejected, got %q", p)
	}
}

// test:acceptance-local-env-rejected (D-296): a local command that needs a build
// tag or an environment L0 does not provide is rejected at intake and the
// message names the item, the dependency and the ci kind.
func TestAcceptanceLocalEnvRejected(t *testing.T) {
	cases := []struct{ name, cmd, l0, want string }{
		{"pg tag", "go test -tags pg -count=1 -run '^TestX$' ./...", "go test ./...", "build tag pg"},
		{"tag quoted list", `go test -tags "integration,pg" ./...`, "go test ./...", "build tag integration"},
		{"env var", "PGHOST=localhost go test ./...", "go test ./...", "environment variable PGHOST"},
		{"database url", "DATABASE_URL=x go test ./...", "go test ./...", "environment variable DATABASE_URL"},
		{"endpoint", "curl -f http://localhost:" + "5432/ping", "go test ./...", "endpoint localhost:" + "5432"},
		{"dsn url", "go run ./cmd/probe postgres://u@db/x", "go test ./...", "postgres://"},
	}
	for _, c := range cases {
		d := draftWith(model.Acceptance{Verify: model.VerifyCommand, VerifyDetail: c.cmd, SandboxOK: true})
		p := problemsOf(d, LocalEnv{L0: c.l0})
		for _, w := range []string{"E-ACC.local_env", "A1", c.want, "verify=ci"} {
			if !strings.Contains(p, w) {
				t.Errorf("%s: problems lack %q:\n%s", c.name, w, p)
			}
		}
	}
	// What L0 itself provides is not a missing dependency; a plain go test is fine.
	for name, c := range map[string]struct{ cmd, l0 string }{
		"plain":       {"go test -count=1 -run '^TestX$' ./internal/x/...", "go test ./..."},
		"tag in l0":   {"go test -tags pg ./...", "go test -tags pg ./..."},
		"env in l0":   {"PGHOST=x go test ./...", "PGHOST=x go test ./..."},
		"gomaxprocs":  {"GOMAXPROCS=2 go test ./...", ""},
		"build flags": {"go test -race -timeout 60s ./...", ""},
	} {
		d := draftWith(model.Acceptance{Verify: model.VerifyCommand, VerifyDetail: c.cmd, SandboxOK: true})
		if p := problemsOf(d, LocalEnv{L0: c.l0}); p != "" {
			t.Errorf("%s must be accepted: %s", name, p)
		}
	}
}

// test:draft-ci-name-checked-against-workflows (D-435): a verify=ci name must be
// a job or workflow name in the project's workflows; an unknown one is rejected
// listing the valid names, and an unreadable workflow set skips the check.
func TestDraftCiNameCheckedAgainstWorkflows(t *testing.T) {
	files := map[string]string{
		".github/workflows/ci-web.yml": "name: ci-web\non: [pull_request]\njobs:\n  web:\n    runs-on: ubuntu-latest\n    steps: []\n  lint:\n    name: Lint code\n    runs-on: ubuntu-latest\n    steps: []\n",
		".github/workflows/bare.yaml":  "on: push\njobs:\n  build:\n    runs-on: x\n",
	}
	env := LocalEnv{Workflows: func() (map[string]string, error) { return files, nil }}
	for _, name := range []string{"ci-web", "web", "Lint code", "bare", "build"} {
		d := draftWith(model.Acceptance{Verify: model.VerifyCI, VerifyDetail: name + ": TestX"})
		if p := problemsOf(d, env); p != "" {
			t.Errorf("%q must be accepted: %s", name, p)
		}
	}
	d := draftWith(model.Acceptance{Verify: model.VerifyCI, VerifyDetail: "web, ci-api: TestX"})
	p := problemsOf(d, env)
	for _, w := range []string{"E-ACC.ci.jobs", "A1", "ci-api", "ci-web", "Lint code", "build"} {
		if !strings.Contains(p, w) {
			t.Errorf("problems lack %q:\n%s", w, p)
		}
	}
	failing := LocalEnv{Workflows: func() (map[string]string, error) { return nil, errors.New("no checkout") }}
	if p := problemsOf(d, failing); p != "" {
		t.Errorf("unreadable workflows must not block: %s", p)
	}
	empty := LocalEnv{Workflows: func() (map[string]string, error) { return map[string]string{}, nil }}
	if p := problemsOf(d, empty); p != "" {
		t.Errorf("no workflow files must not block: %s", p)
	}
}
