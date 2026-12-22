package server

import (
	"testing"
)

// test:requirement-chain-step (D-572): every requirement answer carries where it
// is in 提出 → 开发 → 合并 → 上线, from stored state only: no Run yet is 提出, a
// Run and no merge is 开发, a merge row still pending is 合并, and 上线 only when
// req_live says the running service contains the merge (D-331). A dropped
// requirement is in no step. The merge commit is passed on for the page.
func TestRequirementChainStep(t *testing.T) {
	db := pipelineWorld(t)
	exec(t, db, `INSERT INTO req_live (req_id, project, merged_at, merge_sha, state, how) VALUES ('R-alpha-5', 'alpha', ?, 'abcdef1234567890', 'pending', 'deploy')`, at(pipeNow()))
	bpReq(t, db, "R-alpha-7", "Merged and running", `{"state":"done","merged":1}`)
	exec(t, db, `INSERT INTO req_live (req_id, project, merged_at, merge_sha, state, how, live_at, live_commit) VALUES ('R-alpha-7', 'alpha', ?, '1234567890abcdef', 'live', 'deploy', ?, 'fedcba')`, at(pipeNow()), at(pipeNow()))
	bpReq(t, db, "R-alpha-8", "Done long ago, no merge row", `{"state":"done","merged":1}`)
	src := pipelineSource(db, t)

	want := map[string]string{
		"R-beta-2": "proposed", "R-alpha-1": "dev", "R-beta-1": "dev", "R-alpha-4": "dev",
		"R-alpha-5": "merged", "R-alpha-7": "live", "R-alpha-8": "live", "R-alpha-6": "",
	}
	for id, step := range want {
		var d RequirementDetail
		if code := getJSON(t, src.Handler(), RequirementPath+"?id="+id, &d); code != 200 {
			t.Fatalf("%s = %d", id, code)
		}
		if d.Req.Chain != step {
			t.Errorf("%s chain = %q, want %q", id, d.Req.Chain, step)
		}
	}
	var d RequirementDetail
	getJSON(t, src.Handler(), RequirementPath+"?id=R-alpha-5", &d)
	if d.Req.MergeSHA != "abcdef1234567890" {
		t.Errorf("merge_sha = %q", d.Req.MergeSHA)
	}

	var st Status
	getJSON(t, src.Handler(), "/v1/status", &st)
	for _, r := range st.Requirements {
		if w, ok := want[r.ID]; ok && r.Chain != w {
			t.Errorf("status %s chain = %q, want %q", r.ID, r.Chain, w)
		}
	}
	var rec struct {
		Requirements []Req `json:"requirements"`
	}
	getJSON(t, src.Handler(), RecentPath, &rec)
	got := map[string]string{}
	for _, r := range rec.Requirements {
		got[r.ID] = r.Chain
	}
	if got["R-alpha-5"] != "merged" || got["R-alpha-7"] != "live" {
		t.Errorf("recent chains = %v", got)
	}
}
