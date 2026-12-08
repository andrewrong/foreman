package ops

import (
	"context"
	"testing"
)

// Newest run first, as GitHub lists them. Sha s1 is the latest base push: one
// workflow failed and a later one on the same sha is green. Sha s0 is older.
const runsSplitSha = `{"workflow_runs":[
 {"id":13,"name":"hygiene","status":"completed","conclusion":"success","head_branch":"main","head_sha":"s1"},
 {"id":12,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s1"},
 {"id":11,"name":"checks","status":"completed","conclusion":"success","head_branch":"main","head_sha":"s1"},
 {"id":5,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s0"}]}`

func pollBase(t *testing.T, r *rig) PollResult {
	t.Helper()
	res, err := r.o.Poll(context.Background(), call(), PollInput{Repo: repo(), BaseBranch: "main", Active: true})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// RES-BASE: any failed workflow run on the latest push sha makes the base red,
// even when a later workflow run of the same sha is green.
func TestBaseRedWhenAnyRunOnLatestShaFailed(t *testing.T) {
	r := newRig(t, true)
	setupPoll(r)
	r.f.routes[runsPath] = route{body: runsSplitSha, etag: `"rs"`}
	res := pollBase(t, r)
	if rd, _ := r.m.Get(baseRepo); rd.Capacity != 0 {
		t.Fatalf("base health = %+v, want red", rd)
	}
	if res.BaseRed == nil || res.BaseRed.SHA != "s1" || len(res.BaseRed.Runs) != 1 || res.BaseRed.Runs[0].Name != "ci-go" {
		t.Fatalf("BaseRed = %+v", res.BaseRed)
	}
}

// A failure on an older base sha does not count once a newer push is green.
func TestBaseGreenWhenOnlyOlderShaFailed(t *testing.T) {
	r := newRig(t, true)
	setupPoll(r)
	r.f.routes[runsPath] = route{body: `{"workflow_runs":[
 {"id":20,"name":"ci-go","status":"completed","conclusion":"success","head_branch":"main","head_sha":"s2"},
 {"id":12,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s1"}]}`, etag: `"rg"`}
	res := pollBase(t, r)
	if rd, _ := r.m.Get(baseRepo); rd.Capacity != 1 {
		t.Fatalf("base health = %+v, want green", rd)
	}
	if res.BaseRed != nil {
		t.Fatalf("BaseRed = %+v", res.BaseRed)
	}
}

// The base-red hook of the repository is told once per red sha, with the failed
// runs; a hook that fails is retried by the next poll.
func TestBaseRedHookOncePerSha(t *testing.T) {
	r := newRig(t, true)
	setupPoll(r)
	r.f.routes[runsPath] = route{body: runsSplitSha, etag: `"rs"`}
	var got []BaseRed
	fail := true
	r.o.OnBaseRed(repo(), func(_ context.Context, _ Call, red BaseRed) error {
		got = append(got, red)
		if fail {
			fail = false
			return context.DeadlineExceeded
		}
		return nil
	})
	pollBase(t, r) // hook fails
	pollBase(t, r) // retried, succeeds
	pollBase(t, r) // already handled
	if len(got) != 2 || got[0].SHA != "s1" || got[1].Runs[0].Name != "ci-go" {
		t.Fatalf("hook calls = %+v", got)
	}
	r.f.routes[runsPath] = route{body: `{"workflow_runs":[{"id":20,"name":"ci-go","status":"completed","conclusion":"failure","head_branch":"main","head_sha":"s2"}]}`, etag: `"r2"`}
	pollBase(t, r) // a new red sha
	if len(got) != 3 || got[2].SHA != "s2" {
		t.Fatalf("hook calls = %+v", got)
	}
}
