package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

// test:base-red-quota-is-not-red (D-684): a default branch whose jobs GitHub
// refused for billing reasons is not red: no hook, the merge gate stays open. A
// job that ran its steps, or one the token cannot annotate, stays red.
func TestBaseRedQuotaIsNotRed(t *testing.T) {
	t.Parallel()
	const note = `[{"annotation_level":"failure","message":"The job was not started because recent account payments have failed or your spending limit needs to be increased."}]`
	for name, c := range map[string]struct {
		job   string
		note  route
		isRed bool
	}{
		"refused for billing": {`{"id":7,"conclusion":"failure","steps":[]}`, route{body: note}, false},
		"ran its steps":       {`{"id":7,"conclusion":"failure","steps":[{"name":"go test"}]}`, route{body: note}, true},
		"annotations not shared, repository unknown": {`{"id":7,"conclusion":"failure","steps":[]}`, route{status: 403, body: `{"message":"Resource not accessible by personal access token"}`}, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, true)
			setupPoll(r)
			r.f.routes[runsPath] = route{body: runsSplitSha, etag: `"rs"`}
			r.f.routes["GET /repos/acme/widgets/commits/s1/check-runs"] = route{body: `{"check_runs":[{"id":7,"name":"ci","status":"completed","conclusion":"failure"}]}`}
			r.f.routes["GET /repos/acme/widgets/actions/jobs/7"] = route{body: c.job}
			r.f.routes["GET /repos/acme/widgets/check-runs/7/annotations"] = c.note
			hooked := false
			r.o.OnBaseRed(repo(), func(context.Context, Call, BaseRed) error { hooked = true; return nil })
			res := pollBase(t, r)
			rd, _ := r.m.Get(baseRepo)
			if (res.BaseRed != nil) != c.isRed || hooked != c.isRed || (rd.Capacity == 0) != c.isRed {
				t.Errorf("red %+v hook %v health %+v, want red %v", res.BaseRed, hooked, rd, c.isRed)
			}
		})
	}
}

// test:ci-quota-shape-without-annotations (D-684): the real shape of a refused
// commit (testdata, annotations 403) reads as quota; any other shape does not.
func TestCiQuotaShapeWithoutAnnotations(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile("testdata/quota_refused.json")
	if err != nil {
		t.Fatal(err)
	}
	job := func(d map[string]any, run string, i int) map[string]any {
		return d["jobs"].(map[string]any)[run].([]any)[i].(map[string]any)
	}
	for name, c := range map[string]struct {
		change  func(map[string]any)
		private bool
		noJobs  bool
		want    bool
	}{
		"the sample":              {private: true, want: true},
		"public repository":       {},
		"jobs unreadable":         {private: true, noJobs: true},
		"a failed job ran a step": {private: true, change: func(d map[string]any) { job(d, "503", 1)["steps"] = []any{map[string]any{"name": "go test"}} }},
		"another job ran a step": {private: true, change: func(d map[string]any) {
			jobs := d["jobs"].(map[string]any)
			jobs["501"] = append(jobs["501"].([]any), map[string]any{"id": 9100, "conclusion": "success", "steps": []any{map[string]any{"name": "ok"}}})
		}},
		"self-hosted label": {private: true, change: func(d map[string]any) { job(d, "502", 0)["labels"] = []any{"self-hosted", "linux"} }},
		"a runner assigned": {private: true, change: func(d map[string]any) { job(d, "502", 0)["runner_id"] = 7 }},
		"ran for minutes":   {private: true, change: func(d map[string]any) { job(d, "502", 0)["completed_at"] = "2026-12-29T02:20:00Z" }},
	} {
		t.Run(name, func(t *testing.T) {
			var d map[string]any
			if err := json.Unmarshal(raw, &d); err != nil {
				t.Fatal(err)
			}
			if c.change != nil {
				c.change(d)
			}
			r := newRig(t, true)
			failed := serveRefused(t, r, d, c.private, !c.noJobs)
			got, err := r.o.QuotaBlocked(context.Background(), call(), repo(), "h1", failed)
			if err != nil || got != c.want {
				t.Errorf("blocked %v err %v, want %v", got, err, c.want)
			}
		})
	}
}

// serveRefused serves the commit of the sample as d describes it, every
// annotation read answering 403, and returns its failed job ids.
func serveRefused(t *testing.T, r *rig, d map[string]any, private, jobsReadable bool) []int64 {
	t.Helper()
	encode := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	r.f.routes["GET /repos/acme/widgets"] = route{body: fmt.Sprintf(`{"private":%v}`, private)}
	r.f.routes[runsPath] = route{body: encode(d["runs"])}
	var failed []int64
	for run, list := range d["jobs"].(map[string]any) {
		if jobsReadable {
			r.f.routes["GET /repos/acme/widgets/actions/runs/"+run+"/jobs"] = route{body: encode(map[string]any{"jobs": list})}
		}
		for _, j := range list.([]any) {
			one := j.(map[string]any)
			if one["conclusion"] != "failure" {
				continue
			}
			id := int64(one["id"].(float64))
			failed = append(failed, id)
			r.f.routes[fmt.Sprintf("GET /repos/acme/widgets/actions/jobs/%d", id)] = route{body: encode(one)}
			r.f.routes[fmt.Sprintf("GET /repos/acme/widgets/check-runs/%d/annotations", id)] = route{status: 403, body: `{"message":"Resource not accessible by personal access token"}`}
		}
	}
	return failed
}
