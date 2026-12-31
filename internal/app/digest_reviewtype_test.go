package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:digest-review-counts-by-type (D-162): the digest's review line splits
// the reviews into work step, integrate and fix step reviews, each with its
// count and mean cache-write tokens.
func TestDigestReviewCountsByType(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t, "")
	yesterday := r.clk.Now().AddDate(0, 0, -1)
	r.req("R-demo-1")
	r.step("R-demo-1", model.StepBuild, model.StateDone, model.StageReview)     // S1
	r.step("R-demo-1", model.StepFix, model.StateDone, model.StageReview)       // S2
	r.step("R-demo-1", model.StepIntegrate, model.StateDone, model.StageReview) // S3
	for i, run := range []struct {
		step string
		cw   int
	}{{"S1", 20000}, {"S1", 40000}, {"S2", 10000}, {"S3", 50000}} {
		at := yesterday.Add(time.Duration(i+1) * time.Hour)
		r.runs++
		r.exec(`INSERT INTO runs (id, req_id, step_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, usage)
			VALUES (?, 'R-demo-1', ?, 'reviewer', 'ended', 1, 'x', 1, ?, ?, 'ok', ?)`, fmt.Sprintf("r%d", r.runs), "R-demo-1/"+run.step, ts(at), ts(at.Add(time.Minute)),
			fmt.Sprintf(`{"cost_usd":1,"cache_creation_tokens":%d}`, run.cw))
	}
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := "4 次，平均新写入缓存 30k token，$4.00（步骤 2 次均 30k / 整合 1 次均 50k / 修复 1 次均 10k）"; !strings.Contains(text, want) {
		t.Errorf("digest lacks %q:\n%s", want, text)
	}
}
