package cikit

import (
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/config/schema"
)

const ciYML = `name: CI
on:
  push:
    branches: [main]
  pull_request:
jobs:
  build:
    runs-on: ubuntu-latest
    strategy:
      matrix:
        go: ["1.26", "1.27"]
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
      - name: vet
        run: go vet ./...
      - name: test
        run: go test ./...
      - name: deploy
        run: ./deploy.sh ${{ secrets.TOKEN }}
  lint:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - run: golangci-lint run
  call:
    uses: org/repo/.github/workflows/x.yml@v1
`

func ciNow() time.Time { return time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC) }

// coverAll covers ciYML and the scan.yml of the onboarding test by job id.
func coverAll() schema.Project {
	return schema.Project{CI: []schema.CICheck{
		{Name: "build", L0: []string{"go", "build", "./..."}},
		{Name: "lint", L0: []string{"golangci-lint", "run"}},
		{Name: "call", Workflow: "ci.yml", Job: "call", Waive: "external workflow"},
		{Name: "secrets", Workflow: "scan.yml", Job: "secrets", Waive: "scanned at onboarding"},
	}}
}

func parse(t *testing.T) []Job {
	t.Helper()
	jobs, err := ParseAll(map[string]string{"ci.yml": ciYML})
	if err != nil {
		t.Fatal(err)
	}
	return jobs
}

// test:ci-kit-inventory (D-192): the CI workflow files are parsed, never run.
// "on" is not the boolean true, a matrix is one job, checkout/setup uses are
// ignored, a reusable workflow is not expanded, and a candidate l0 is offered
// only for a plain command (not for secrets).
func TestCiKitInventory(t *testing.T) {
	jobs := parse(t)
	if len(jobs) != 3 {
		t.Fatalf("want 3 jobs (matrix is one job), got %d: %+v", len(jobs), jobs)
	}
	build := jobs[0]
	if build.ID != "build" || build.Key() != "ci.yml#build" || len(build.Steps) != 3 {
		t.Fatalf("build: %+v", build)
	}
	if c := build.Steps[0].Candidate; len(c) != 3 || c[0] != "go" || c[1] != "vet" {
		t.Fatalf("vet candidate: %v", c)
	}
	if build.Steps[2].Candidate != nil {
		t.Fatalf("a command with secrets must have no candidate: %v", build.Steps[2].Candidate)
	}
	if !jobs[2].Reusable {
		t.Fatalf("call must be a reusable workflow job: %+v", jobs[2])
	}
	if _, err := ParseAll(map[string]string{"bad.yml": "jobs: [", "ci.yml": ciYML}); err == nil {
		t.Fatal("a broken file must be an error")
	} else if jobs, _ := ParseAll(map[string]string{"bad.yml": "jobs: [", "ci.yml": ciYML}); len(jobs) != 3 {
		t.Fatalf("the files that parse are still listed: %d", len(jobs))
	}
}

// test:ci-kit-coverage (D-192): a row naming only the job covers the job; a row
// keyed by name still works; steps are covered one by one; a row that matches
// nothing is unknown; a waive without a reason or with an expired date is a gap.
func TestCiKitCoverage(t *testing.T) {
	jobs := parse(t)
	none := Compare(jobs, schema.Project{}, nil, ciNow())
	if !none.NoRows || none.Count() < 3 {
		t.Fatalf("no [[ci]]: every job is a gap, got %d", none.Count())
	}
	p := schema.Project{CI: []schema.CICheck{
		{Name: "build", L0: []string{"go", "build", "./..."}},                                        // by name: covers the job
		{Name: "lint", Workflow: "ci.yml", Job: "lint", Waive: "slow", WaiveUntil: "2026-12-20"},     // live waive
		{Name: "call", Workflow: "ci.yml", Job: "call", Waive: "external", WaiveUntil: "2026-01-01"}, // expired: gap
		{Name: "ghost", L0: []string{"true"}},
	}}
	r := Compare(jobs, p, nil, ciNow())
	if r.Count() != 1 || r.Gaps[0].Job.ID != "call" {
		t.Fatalf("only the expired waive is a gap: %+v", r.Gaps)
	}
	if len(r.Unknown) != 1 || r.Unknown[0] != "ghost" {
		t.Fatalf("unknown rows: %v", r.Unknown)
	}
	d := r.Detail()
	if !strings.Contains(d, "call") || !strings.Contains(d, "[[ci]]") || !strings.Contains(d, "foreman onboard") {
		t.Fatalf("detail must list the gap, a snippet and the not-run notice:\n%s", d)
	}
	if strings.Contains(d, "OB-13") {
		t.Fatalf("the notice names the removed item OB-13 (D-681):\n%s", d)
	}
	stepRows := schema.Project{CI: []schema.CICheck{
		{Name: "vet", Workflow: "ci.yml", Job: "build", Step: "vet", L0: []string{"go", "vet", "./..."}},
	}}
	r = Compare(jobs, stepRows, nil, ciNow())
	for _, g := range r.Gaps {
		if g.Job.ID == "build" && len(g.Steps) != 2 {
			t.Fatalf("one of three steps covered: %+v", g.Steps)
		}
	}
}
