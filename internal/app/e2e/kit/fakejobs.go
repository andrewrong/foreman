package kit

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
)

// answerNoChecks serves what differs for a token without the Checks permission
// (NoChecks) and reports whether it answered.
func (f *FakeGitHub) answerNoChecks(w http.ResponseWriter, method, path string) bool {
	switch {
	case !f.NoChecks:
		return false
	case strings.HasSuffix(path, "/check-runs") || strings.HasSuffix(path, "/annotations"):
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"message":"Resource not accessible by personal access token"}`))
	case method == http.MethodGet && path == "/repos/acme/widgets":
		_ = json.NewEncoder(w).Encode(map[string]any{"name": "widgets", "private": !f.Public})
	default:
		return false
	}
	return true
}

// job is a finished job of the fake CI as the Actions API encodes it. A job
// with NoSteps never got a runner and ended within seconds.
func (f *FakeGitHub) job(id int64) map[string]any {
	out := f.Jobs[id]
	steps := []map[string]any{{"name": "Run make", "status": "completed", "conclusion": out.Conclusion}}
	runner, name := 5, "GitHub Actions 5"
	if out.NoSteps {
		steps, runner, name = []map[string]any{}, 0, ""
	}
	labels := out.Labels
	if labels == nil {
		labels = []string{"ubuntu-latest"}
	}
	return map[string]any{"id": id, "name": "ci", "status": "completed", "conclusion": out.Conclusion, "steps": steps,
		"runner_id": runner, "runner_name": name, "labels": labels,
		"started_at": "2026-12-29T02:15:58Z", "completed_at": "2026-12-29T02:16:07Z"}
}

// listJobs is the job list of the run in path; like the check runs, each read
// advances the fake CI one phase.
func (f *FakeGitHub) listJobs(path, base string, out func(any)) {
	run, _ := strconv.ParseInt(strings.TrimSuffix(strings.TrimPrefix(path, base+"/actions/runs/"), "/jobs"), 10, 64)
	jobs := []map[string]any{}
	for sha, h := range f.Heads {
		if h.Run != run {
			continue
		}
		for _, c := range f.CheckRuns(sha) {
			one := map[string]any{"id": c.ID, "name": c.Name, "status": c.Status, "head_sha": sha}
			if c.Status == "completed" {
				one = f.job(c.ID)
				one["head_sha"] = sha
			}
			jobs = append(jobs, one)
		}
	}
	out(map[string]any{"total_count": len(jobs), "jobs": jobs})
}
