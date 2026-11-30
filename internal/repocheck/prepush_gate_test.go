package repocheck

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gateSHA() string { return strings.Repeat("ab12", 10) }

type fakeRun struct {
	ID         int
	Name       string
	Status     string
	Conclusion string
}

// gateRun runs tools/hooks/prepush-ci-gate.sh the way pre-commit does at the
// pre-push stage, against a fake GitHub API answering status and body.
func gateRun(t *testing.T, ref, sha string, status int, body string) (int, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		want := "/repos/o/r/actions/runs"
		if r.URL.Path != want || r.URL.Query().Get("head_sha") != gateSHA() {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer srv.Close()
	cmd := exec.Command("bash", filepath.Join(repoRoot(t), "tools/hooks/prepush-ci-gate.sh"))
	cmd.Env = append(os.Environ(),
		"FOREMAN_GITHUB_API="+srv.URL,
		"PRE_COMMIT_REMOTE_URL=https://github.com/o/r.git",
		"PRE_COMMIT_REMOTE_BRANCH="+ref,
		"PRE_COMMIT_TO_REF="+sha)
	out, err := cmd.CombinedOutput()
	if err == nil {
		return 0, string(out)
	}
	ee, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("run gate: %v", err)
	}
	return ee.ExitCode(), string(out)
}

func runsJSON(runs ...fakeRun) string {
	var parts []string
	for _, r := range runs {
		parts = append(parts, fmt.Sprintf(`{"id":%d,"name":%q,"status":%q,"conclusion":%q}`, r.ID, r.Name, r.Status, r.Conclusion))
	}
	return `{"total_count":` + fmt.Sprint(len(runs)) + `,"workflow_runs":[` + strings.Join(parts, ",") + `]}`
}

// TestPrepushRefusesUntestedCommit is test:prepush-refuses-untested-commit (D-115):
// a push to dev/v1 or main needs the commit's latest test run green on GitHub.
func TestPrepushRefusesUntestedCommit(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		ref    string
		sha    string
		status int
		body   string
		refuse bool
	}{
		{"green latest run passes", "refs/heads/dev/v1", gateSHA(), 200,
			runsJSON(fakeRun{5, "test", "completed", "success"}), false},
		{"main is gated too", "refs/heads/main", gateSHA(), 200,
			runsJSON(fakeRun{5, "test", "completed", "failure"}), true},
		{"failed latest run refused", "refs/heads/dev/v1", gateSHA(), 200,
			runsJSON(fakeRun{4, "test", "completed", "success"}, fakeRun{5, "test", "completed", "failure"}), true},
		{"older failed run superseded by green passes", "refs/heads/dev/v1", gateSHA(), 200,
			runsJSON(fakeRun{9, "test", "completed", "success"}, fakeRun{3, "test", "completed", "failure"}), false},
		{"unfinished latest run refused", "refs/heads/dev/v1", gateSHA(), 200,
			runsJSON(fakeRun{3, "test", "completed", "success"}, fakeRun{4, "test", "in_progress", ""}), true},
		{"other workflow's green run is not a test run", "refs/heads/dev/v1", gateSHA(), 200,
			runsJSON(fakeRun{5, "lint", "completed", "success"}), true},
		{"no runs refused", "refs/heads/dev/v1", gateSHA(), 200, runsJSON(), true},
		{"API 500 refused", "refs/heads/dev/v1", gateSHA(), 500, `{"message":"boom"}`, true},
		{"rate limit refused", "refs/heads/dev/v1", gateSHA(), 403, `{"message":"API rate limit exceeded for this address."}`, true},
		{"unparsable answer refused", "refs/heads/dev/v1", gateSHA(), 200, `<html>`, true},
		{"ci branch not checked", "refs/heads/ci/x", gateSHA(), 500, ``, false},
		{"task branch not checked", "refs/heads/task/y", gateSHA(), 200, runsJSON(), false},
		{"ref deletion passes", "refs/heads/dev/v1", strings.Repeat("0", 40), 500, ``, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			code, out := gateRun(t, tc.ref, tc.sha, tc.status, tc.body)
			if tc.refuse && code == 0 {
				t.Fatalf("push passed, want refusal")
			}
			if !tc.refuse && code != 0 {
				t.Fatalf("push refused (exit %d): %s", code, out)
			}
			if tc.refuse && !strings.Contains(out, "ci/<name>") {
				t.Errorf("refusal does not tell to push to ci/<name> first: %q", out)
			}
		})
	}
}
