package app

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/spec/model"
)

// test:review-cache-write-measured (D-155): the digest shows how many reviews
// ran and the mean cache-write tokens per review, so the review packet's
// effect can be compared before and after; other roles do not count.
func TestReviewCacheWriteMeasured(t *testing.T) {
	t.Parallel()
	r := newDigestRig(t, "")
	yesterday := r.clk.Now().AddDate(0, 0, -1)
	r.req("R-demo-1")
	r.step("R-demo-1", model.StepBuild, model.StateRunning, model.StageReview)
	for i, cw := range []int{40000, 20000} {
		at := yesterday.Add(time.Duration(i+1) * time.Hour)
		r.runs++
		r.exec(`INSERT INTO runs (id, req_id, role, status, spec_version, dir, config_rev, started_at, ended_at, outcome, usage)
			VALUES (?, 'R-demo-1', 'reviewer', 'ended', 1, 'x', 1, ?, ?, 'ok', ?)`, fmt.Sprintf("r%d", r.runs), ts(at), ts(at.Add(time.Minute)),
			fmt.Sprintf(`{"cost_usd":1,"cache_creation_tokens":%d}`, cw))
	}
	r.run("R-demo-1", "coder", "ok", yesterday.Add(5*time.Hour), yesterday.Add(6*time.Hour), 3)
	text, err := r.d.Build(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := "评审 昨天 2 次，平均新写入缓存 30k token，$2.00"; !strings.Contains(text, want) {
		t.Errorf("digest lacks %q:\n%s", want, text)
	}
}
