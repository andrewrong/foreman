package integrate

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/forge/ops"
	ctxmd "github.com/andrewrong/foreman/internal/stage/context"
)

// timed encodes runs as GitHub does: the end of a run is updated_at.
func timed(runs []ops.Run) (out []any) {
	for _, r := range runs {
		out = append(out, struct {
			ops.Run
			Updated time.Time `json:"updated_at,omitzero"`
		}{r, r.UpdatedAt})
	}
	return out
}

// test:l1-stale-failure-rerun (D-646): a failed run that ended before the
// latest repair round is rerun once per head instead of being judged again.
func TestL1StaleFailureRerun(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	cases := []struct {
		name                     string
		ended, reworked, rerunAt time.Time
		spent                    int
		want                     ctxmd.L1State
		reruns                   int
	}{
		{"ended before the repair round", ago(time.Hour), ago(time.Minute), time.Time{}, 0, ctxmd.L1Rerun, 1},
		{"ended after the repair round", ago(time.Minute), ago(time.Hour), time.Time{}, 0, ctxmd.L1Fail, 0},
		{"no repair round", ago(time.Hour), time.Time{}, time.Time{}, 0, ctxmd.L1Fail, 0},
		{"no end time", time.Time{}, ago(time.Minute), time.Time{}, 0, ctxmd.L1Fail, 0},
		{"rerun already spent", ago(time.Hour), ago(time.Minute), time.Time{}, 1, ctxmd.L1Fail, 0},
		{"rerun not yet visible", ago(time.Hour), ago(time.Minute), ago(10 * time.Second), 1, ctxmd.L1Pending, 0},
		{"rerun never showed up", ago(time.Hour), ago(30 * time.Minute), ago(20 * time.Minute), 1, ctxmd.L1Fail, 0},
		{"rerun failed", ago(5 * time.Second), ago(time.Hour), ago(time.Minute), 1, ctxmd.L1Fail, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			w.gh.logs = map[int64]string{}
			w.gh.runs = []ops.Run{{ID: 41, Status: "completed", Conclusion: "failure", UpdatedAt: c.ended}}
			w.gh.logs[1] = "--- FAIL: TestSum (0.00s)\n"
			var marked []string
			req := w.l1([]ops.CheckRun{failedJob(1, "ci", "failure")}, c.spent, &marked)
			req.ReworkedAt, req.RerunAt, req.Now = c.reworked, c.rerunAt, now
			res, err := ctxmd.ReadL1(context.Background(), ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}, req)
			if err != nil || res.State != c.want || w.reruns() != c.reruns || len(marked) != c.reruns {
				t.Errorf("state %v err %v reruns %d marked %v, want %v and %d", res.State, err, w.reruns(), marked, c.want, c.reruns)
			}
			if c.want == ctxmd.L1Pending && res.Event != nil {
				t.Errorf("event %+v while the rerun is pending", res.Event)
			}
		})
	}
}

// test:l1-rerun-refused-reason (D-646): GitHub refuses the rerun: the failure
// stands, the log says why, and it is appended, so the repeat signature stays.
func TestL1RerunRefusedReason(t *testing.T) {
	t.Parallel()
	w := newWorld(t)
	w.gh.logs = map[int64]string{}
	w.gh.runs = []ops.Run{{ID: 41, Status: "completed", Conclusion: "failure"}}
	w.gh.logs[1] = "--- FAIL: TestSum (0.00s)\n"
	w.gh.rerunStatus = http.StatusConflict
	var marked []string
	env := ctxmd.L1Env{Ops: w.env.Ops, Repo: w.env.Repo}
	plain, err := ctxmd.ReadL1(context.Background(), env, w.l1([]ops.CheckRun{failedJob(1, "ci", "failure")}, 1, &marked))
	if err != nil || plain.Event == nil {
		t.Fatal(plain, err)
	}
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	w.gh.runs[0].UpdatedAt = now.Add(-time.Hour)
	req := w.l1([]ops.CheckRun{failedJob(1, "ci", "failure")}, 0, &marked)
	req.ReworkedAt, req.Now = now, now
	res, err := ctxmd.ReadL1(context.Background(), env, req)
	if err != nil || res.State != ctxmd.L1Fail || res.Event == nil {
		t.Fatal(res, err)
	}
	if !strings.Contains(res.Event.LogTail, "could not re-run") || !strings.Contains(res.Event.LogTail, "409") {
		t.Errorf("log tail lacks the refusal:\n%s", res.Event.LogTail)
	}
	if !strings.HasPrefix(res.Event.LogTail, plain.Event.LogTail) { // the repeat signature reads the first failing line
		t.Errorf("the refusal is not appended to the same log:\n%s", res.Event.LogTail)
	}
}
