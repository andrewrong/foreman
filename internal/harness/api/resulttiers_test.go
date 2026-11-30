package api

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The incident of R-optdesk-31: a valid coder result with one discovery whose
// evidence used a field name the schema does not know.
const coderWithBadDiscovery = `{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok",
 "commits":["a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1"],
 "acceptance":[{"id":"A1","result":"pass","evidence":"TestX"}],
 "discoveries":[
  {"kind":"answer","text":"wrapper behaves differently","evidence":{"file":"wrapper.py lines 401 to 419"}},
  {"kind":"note","text":"kept"},
  {"kind":"answer","text":"wrong type","evidence":"wrapper.py line 1"}]}`

func TestResultMalformedDiscoveryDropped(t *testing.T) {
	ctx := ResultContext{RunID: "R-1/S1/r1", Role: RoleCoder, Scope: "step", AcceptanceIDs: []string{"A1"}}
	r, err := ValidateResult([]byte(coderWithBadDiscovery), ctx)
	if err != nil {
		t.Fatalf("a malformed discovery must not reject the result: %v", err)
	}
	if len(r.Discoveries) != 1 || r.Discoveries[0].Text != "kept" {
		t.Errorf("discoveries %+v; want only the valid note", r.Discoveries)
	}
	if len(r.Dropped) != 2 || !strings.Contains(r.Dropped[0], "discovery 0") || !strings.Contains(r.Dropped[1], "discovery 2") {
		t.Errorf("dropped record %q; want entries 0 and 2", r.Dropped)
	}
	if len(r.Commits) != 1 || len(r.Acceptance) != 1 {
		t.Errorf("core fields lost: %+v", r)
	}
}

func TestResultCoreFieldStillRejected(t *testing.T) {
	ctx := ResultContext{RunID: "R-1/S1/r1", Role: RoleCoder, Scope: "step"}
	bad := strings.Replace(coderWithBadDiscovery, "a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1a1", "abc123", 1)
	wantProblem(t, bad, ctx, "not a full 40-character")
	wantProblem(t, strings.Replace(coderWithBadDiscovery, `"status":"ok"`, `"status":"done"`, 1), ctx, "status")
	// A discoveries field that is not even a list is auxiliary too.
	notList := strings.Replace(coderWithBadDiscovery, `"discoveries":[`, `"discoveries":{"x":[`, 1)
	notList = strings.Replace(notList, `]}`, `]}}`, 1)
	if _, err := ValidateResult([]byte(notList), ctx); err != nil {
		t.Errorf("discoveries of the wrong shape rejected the result: %v", err)
	}
}

func TestResultCheckFileMessages(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "result.json")
	ctx := ResultContext{RunID: "R-1/S1/r1", Role: RoleCoder, Scope: "step"}

	problems, _ := CheckResultFile(path, ctx)
	if len(problems) != 1 || !strings.Contains(problems[0], "missing") {
		t.Errorf("missing file: %q", problems)
	}
	if err := os.WriteFile(path, []byte(coderWithBadDiscovery), 0o600); err != nil {
		t.Fatal(err)
	}
	problems, warnings := CheckResultFile(path, ctx)
	if len(problems) != 0 || len(warnings) != 2 || !strings.Contains(warnings[0], "will be dropped") {
		t.Errorf("valid file with bad discoveries: problems %q warnings %q", problems, warnings)
	}
	if err := os.WriteFile(path, []byte(`{"schema_version":1,"run_id":"R-1/S1/r1","role":"coder","status":"ok"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	problems, _ = CheckResultFile(path, ctx)
	if len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), "commits") {
		t.Errorf("missing commits not reported: %q", problems)
	}
}
