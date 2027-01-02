package shipcmd_test

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/andrewrong/foreman/internal/ops/ship"
)

// test:ship-command-names-first-ci-failure (D-737): `foreman ship` against a
// GitHub whose first CI attempt fails and whose rerun passes prints what the
// first attempt failed on and keeps it in the run record.
func TestShipCommandNamesFirstCiFailure(t *testing.T) {
	t.Parallel()
	e := newShipEnv(t)
	reran := false
	e.actions = func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/actions/runs"):
			conclusion, attempt := "failure", 1
			if reran {
				conclusion, attempt = "success", 2
			}
			at := e.now().UTC().Format(time.RFC3339)
			fmt.Fprintf(w, `{"workflow_runs":[{"id":7,"name":"test","event":"push","status":"completed","conclusion":%q,"run_number":1,"run_attempt":%d,"created_at":%q}]}`, conclusion, attempt, at)
		case strings.HasSuffix(path, "/actions/runs/7/jobs"):
			fmt.Fprint(w, `{"jobs":[{"id":5,"name":"rest","conclusion":"failure"}]}`)
		case strings.HasSuffix(path, "/actions/jobs/5/logs"):
			http.Redirect(w, r, "/blob", http.StatusFound)
		case path == "/blob":
			fmt.Fprint(w, "2027-01-02T03:50:00.0000000Z --- FAIL: TestFlaky (1.00s)\n")
		case strings.HasSuffix(path, "/actions/runs/7/rerun-failed-jobs"):
			reran = true
			w.WriteHeader(http.StatusCreated)
		default:
			http.NotFound(w, r)
		}
	}
	code, out := e.ship("--skip", "deadcode", "--skip", "advisor", "--no-deploy", "task/feature")
	if code != ship.ExitOK || !strings.Contains(out, "rest: TestFlaky") {
		t.Fatalf("exit %d:\n%s", code, out)
	}
	rec, err := ship.Latest(filepath.Join(e.repo, ".local", "logs", "ship"))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rest: TestFlaky"}; !slices.Equal(rec.CIFailed, want) {
		t.Errorf("record %q, want %q", rec.CIFailed, want)
	}
}
