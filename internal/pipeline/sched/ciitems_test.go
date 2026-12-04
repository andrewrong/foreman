package sched

import (
	"strings"
	"testing"

	"github.com/andrewrong/foreman/internal/pipeline/sched/rows"
	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:ci-items-reach-stages-and-reviewer (D-296): the verify=ci items of a
// requirement become the CI items of the check job (with their job names), the
// CI jobs of the integrate and merge jobs, and the reviewer's brief says they
// are verified by those CI jobs and not executed locally.
func TestCiItemsReachStagesAndReviewer(t *testing.T) {
	out := []model.Acceptance{
		{ID: "A1", Verify: model.VerifyCommand, VerifyDetail: "test -f a.txt"},
		{ID: "A2", Verify: model.VerifyCI, VerifyDetail: "test-pg, test-db: needs a real postgres"},
		{ID: "A3", Verify: model.VerifyCI, VerifyDetail: "test-pg"},
	}
	if got := rows.ExecutableAcceptance(out, []string{"A1", "A2"}); len(got) != 1 || got[0].ID != "A1" {
		t.Fatalf("executable = %+v, want only A1", got)
	}
	items := rows.CIItems(out, []string{"A1", "A2", "A3"})
	if len(items) != 2 || items[0].ID != "A2" || strings.Join(items[0].Jobs, ",") != "test-pg,test-db" {
		t.Fatalf("CI items = %+v", items)
	}
	if jobs := rows.CIJobs(items); strings.Join(jobs, ",") != "test-pg,test-db" {
		t.Fatalf("CI jobs = %v, want test-pg,test-db once each", jobs)
	}
	text := rows.ChecksText(rows.Req{Spec: model.Spec{Outcome: out}}, rows.Step{Acceptance: []string{"A1", "A2", "A3"}})
	if !strings.Contains(text, "A2, A3") || !strings.Contains(text, "verified by the CI jobs") || !strings.Contains(text, "test-pg") {
		t.Errorf("reviewer text lacks the CI items:\n%s", text)
	}
}
